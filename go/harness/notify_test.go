package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// chat is a fake Telegram that records what it was sent, optionally hanging.
type chat struct {
	mu       sync.Mutex
	texts    []string
	hang     chan struct{} // when non-nil, requests block until it is closed
	requests atomic.Int32
	server   *httptest.Server
}

func newChat(t *testing.T) *chat {
	t.Helper()
	c := &chat{}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.requests.Add(1)
		if c.hang != nil {
			<-c.hang
		}
		if !strings.HasPrefix(r.URL.Path, "/bot") || !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var msg map[string]string
		_ = json.Unmarshal(body, &msg)
		c.mu.Lock()
		c.texts = append(c.texts, msg["text"])
		c.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *chat) received() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestNotifyDoesNotBlockWhenTheTransportHangs(t *testing.T) {
	c := newChat(t)
	c.hang = make(chan struct{})
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithLogger(quiet()), WithCloseTimeout(50*time.Millisecond), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			tg.Notify(context.Background(), Alert, "position open with no stop")
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Notify blocked on a hung transport; a notifier that can stall the trading loop is exactly the failure this file exists to prevent")
	}

	if err := tg.Close(); err == nil {
		t.Error("Close must report that it gave up with messages undelivered")
	}
	close(c.hang)
}

func TestOverflowDropsOldestAndReportsTheCount(t *testing.T) {
	c := newChat(t)
	c.hang = make(chan struct{})
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithQueueSize(3), WithLogger(quiet()), WithCloseTimeout(2*time.Second), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	// The first message is taken by the worker and hangs in flight; the
	// next three fill the queue; the last two evict the oldest queued.
	for _, m := range []string{"m0", "m1", "m2", "m3", "m4", "m5"} {
		tg.Notify(context.Background(), Info, m)
		time.Sleep(5 * time.Millisecond)
	}
	if got := tg.Dropped(); got != 2 {
		t.Errorf("two messages must have been dropped, counter says %d", got)
	}
	close(c.hang)
	if err := tg.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	got := c.received()
	if strings.Join(got, ",") != "m0,m3,m4,m5" {
		t.Errorf("the newest messages survive and the oldest are dropped; delivered %v", got)
	}
}

func TestCloseDrainsPendingMessagesWithinItsDeadline(t *testing.T) {
	c := newChat(t)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		tg.Notify(context.Background(), Warn, "w")
	}
	start := time.Now()
	if err := tg.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Error("Close took too long draining a healthy transport")
	}
	if n := len(c.received()); n != 20 {
		t.Errorf("Close must deliver everything queued, delivered %d of 20", n)
	}
	if tg.Sent() != 20 || tg.Failed() != 0 {
		t.Errorf("counters: sent %d failed %d", tg.Sent(), tg.Failed())
	}
	if got := c.received()[0]; got != "[WARN] w" {
		t.Errorf("a warning is prefixed so the chat shows urgency, got %q", got)
	}
	if err := tg.Close(); err != nil {
		t.Errorf("a second Close must be safe, got %v", err)
	}
}

func TestAFailingTransportIsCountedNotRaised(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	var buf strings.Builder
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil))
	tg, err := NewTelegram("s3cret-token", "chat", WithBaseURL(server.URL), WithLogger(log), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	tg.Notify(context.Background(), Info, "hello")
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	if tg.Failed() != 1 {
		t.Errorf("a refused send is counted, got %d", tg.Failed())
	}
	mu.Lock()
	logged := buf.String()
	mu.Unlock()
	if !strings.Contains(logged, "notification failed") {
		t.Errorf("the failure must be logged, got %q", logged)
	}
	if strings.Contains(logged, "s3cret-token") {
		t.Errorf("the bot token leaked into the log: %s", logged)
	}
}

func TestATransportErrorRedactsTheToken(t *testing.T) {
	// A closed server makes client.Do fail, and net/http's error quotes the
	// URL — which carries the token in its path.
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	tg, err := NewTelegram("s3cret-token", "chat", WithBaseURL(url), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	if err := tg.send(context.Background(), message{level: Info, text: "x"}); err == nil || strings.Contains(err.Error(), "s3cret-token") {
		t.Errorf("a transport error must not carry the token: %v", err)
	}
	_ = tg.Close()
}

func TestARefusedSendSurfacesTelegramsDescription(t *testing.T) {
	const token = "123456:s3cret-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		// A description that (absurdly) echoes the token must still be redacted.
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message is too long (bot` + token + `)"}`))
	}))
	t.Cleanup(server.Close)
	var buf strings.Builder
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil))
	tg, err := NewTelegram(token, "chat", WithBaseURL(server.URL), WithLogger(log), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}

	err = tg.send(context.Background(), message{level: Info, text: "x"})
	if err == nil || !strings.Contains(err.Error(), "telegram returned HTTP 400: Bad Request: message is too long") {
		t.Errorf("the error must carry Telegram's description, got %v", err)
	}
	if err != nil && (strings.Contains(err.Error(), token) || strings.Contains(err.Error(), server.URL)) {
		t.Errorf("the error must carry neither the token nor the URL: %v", err)
	}

	tg.Notify(context.Background(), Info, "hello")
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	logged := buf.String()
	mu.Unlock()
	if !strings.Contains(logged, "notification failed") || !strings.Contains(logged, "message is too long") {
		t.Errorf("the failure log must carry the description, got %q", logged)
	}
	if strings.Contains(logged, token) {
		t.Errorf("the bot token leaked into the log: %s", logged)
	}
}

func TestALongDescriptionIsCapped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(strings.Repeat("é", 10000))) // not JSON, and longer than the read cap
	}))
	t.Cleanup(server.Close)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tg.Close() }()
	err = tg.send(context.Background(), message{level: Info, text: "x"})
	if err == nil {
		t.Fatal("a 502 must fail")
	}
	desc := strings.TrimPrefix(err.Error(), "telegram returned HTTP 502: ")
	if n := utf8.RuneCountInString(strings.TrimSuffix(desc, "...")); n != errDescLimit {
		t.Errorf("description capped at %d runes, got %d", errDescLimit, n)
	}
	if !utf8.ValidString(err.Error()) {
		t.Error("the error must be valid UTF-8")
	}
}

// stripPart removes a "(i/n) " prefix and checks it numbers part i of n.
func stripPart(t *testing.T, s string, i, n int) string {
	t.Helper()
	prefix := fmt.Sprintf("(%d/%d) ", i, n)
	if !strings.HasPrefix(s, prefix) {
		t.Fatalf("part %d must start with %q, got %q", i, prefix, s[:min(len(s), 20)])
	}
	return strings.TrimPrefix(s, prefix)
}

func TestALongMessageIsSplitIntoOrderedChunks(t *testing.T) {
	var lines []string
	for i := 0; i < 400; i++ {
		lines = append(lines, fmt.Sprintf("line %03d: RELIANCE qty 10 @ 2500.00 stop 2400.00", i))
	}
	text := strings.Join(lines, "\n")
	c := newChat(t)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	tg.Notify(context.Background(), Alert, text)
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	got := c.received()
	if len(got) < 2 {
		t.Fatalf("a %d-byte text must be split, got %d message(s)", len(text), len(got))
	}
	var whole strings.Builder
	for i, s := range got {
		if len(s) > 4096 {
			t.Errorf("part %d is %d bytes, over Telegram's limit", i+1, len(s))
		}
		body := stripPart(t, s, i+1, len(got))
		if i < len(got)-1 && !strings.HasSuffix(body, "\n") {
			t.Errorf("part %d must end at a line boundary, ends %q", i+1, body[len(body)-10:])
		}
		whole.WriteString(body)
	}
	if whole.String() != "[ALERT] "+text {
		t.Error("the parts must reassemble to the prefixed original")
	}
	if tg.Sent() != 1 || tg.Failed() != 0 {
		t.Errorf("one logical message: sent %d failed %d", tg.Sent(), tg.Failed())
	}
}

func TestAShortMessageIsNotNumbered(t *testing.T) {
	text := strings.Repeat("a", 4096-len("[WARN] "))
	if got := splitText("[WARN] "+text, telegramMaxText, telegramChunk); len(got) != 1 {
		t.Errorf("a text at exactly the limit is sent whole, got %d parts", len(got))
	}
	if got := splitText("[WARN] "+text+"a", telegramMaxText, telegramChunk); len(got) != 2 {
		t.Errorf("one byte over the limit splits, got %d parts", len(got))
	}
}

func TestSplittingMultibyteTextDoesNotCorruptIt(t *testing.T) {
	// One overlong line of 3- and 4-byte runes forces hard splits that would
	// land inside a rune if the splitter counted bytes naively.
	text := strings.Repeat("₹日本😀", 2000)
	c := newChat(t)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	tg.Notify(context.Background(), Info, text)
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	got := c.received()
	if len(got) < 2 {
		t.Fatalf("expected a split, got %d message(s)", len(got))
	}
	var whole strings.Builder
	for i, s := range got {
		if !utf8.ValidString(s) {
			t.Errorf("part %d is not valid UTF-8: a rune was cut", i+1)
		}
		if units := len(utf16.Encode([]rune(s))); units > 4096 {
			t.Errorf("part %d is %d UTF-16 units, over Telegram's limit", i+1, units)
		}
		whole.WriteString(stripPart(t, s, i+1, len(got)))
	}
	if whole.String() != text {
		t.Error("the parts must reassemble to the original multibyte text")
	}
}

func TestAFailedChunkAbortsTheRest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 5"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tg.Close() }()
	err = tg.send(context.Background(), message{level: Info, text: strings.Repeat("x\n", 6000)})
	if err == nil || !strings.Contains(err.Error(), "part 2/3") || !strings.Contains(err.Error(), "retry after 5") {
		t.Errorf("the error must name the failed part and Telegram's reason, got %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("parts after a failure must not be sent, server saw %d calls", n)
	}
}

func TestDiscardAndMultiSatisfyTheInterface(t *testing.T) {
	var n Notifier = Discard{}
	n.Notify(context.Background(), Alert, "nothing happens")

	c := newChat(t)
	tg, err := NewTelegram("tok", "chat", WithBaseURL(c.server.URL), WithLogger(quiet()), WithRate(0))
	if err != nil {
		t.Fatal(err)
	}
	Multi{Discard{}, tg}.Notify(context.Background(), Info, "fan out")
	if err := tg.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.received(); len(got) != 1 || got[0] != "fan out" {
		t.Errorf("Multi must reach every notifier, chat saw %v", got)
	}
}

func TestNewTelegramNeedsCredentials(t *testing.T) {
	if _, err := NewTelegram("", "chat"); err == nil {
		t.Error("a notifier with no token cannot send; refuse at construction")
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
