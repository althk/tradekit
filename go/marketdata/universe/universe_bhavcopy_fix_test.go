package universe

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseBhavcopyRejectsNonBhavcopy(t *testing.T) {
	if _, err := ParseBhavcopy([]byte("<html><body>Under maintenance</body></html>\n"), time.Now()); err == nil {
		t.Fatal("expected an error for an HTML body")
	}
}

func TestBhavcopyDropsInvalidCacheFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>maintenance</html>\n"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := &Client{BaseURL: srv.URL, HomeURL: srv.URL, CacheDir: dir}
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	if _, err := c.Bhavcopy(context.Background(), day); err == nil {
		t.Fatal("expected an error for an invalid bhavcopy")
	}
	if _, err := os.Stat(filepath.Join(dir, "sec_bhavdata_full_21122026.csv")); !os.IsNotExist(err) {
		t.Fatalf("invalid file must not stay cached, stat err=%v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) > 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestParseBhavcopyIncludesEQBEBZ(t *testing.T) {
	body := "SYMBOL,SERIES,DATE1,PREV_CLOSE,OPEN_PRICE,HIGH_PRICE,LOW_PRICE,LAST_PRICE,CLOSE_PRICE,AVG_PRICE,TTL_TRD_QNTY,TURNOVER_LACS,NO_OF_TRADES,DELIV_QTY,DELIV_PER\n" +
		"AAA,EQ,21-Dec-2026,100,100,101,99,100,100,100,1000,1,1,1,1\n" +
		"BBB,BE,21-Dec-2026,100,100,101,99,100,100,100,1000,1,1,1,1\n" +
		"CCC,BZ,21-Dec-2026,100,100,101,99,100,100,100,1000,1,1,1,1\n" +
		"DDD,SM,21-Dec-2026,100,100,101,99,100,100,100,1000,1,1,1,1\n" +
		"EEE,GB,21-Dec-2026,100,100,101,99,100,100,100,1000,1,1,1,1\n"
	rows, err := ParseBhavcopy([]byte(body), time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ParseBhavcopy: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows (%+v), want 3 (EQ, BE, BZ)", len(rows), rows)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key.Symbol] = r.Series
	}
	if got["AAA"] != "EQ" || got["BBB"] != "BE" || got["CCC"] != "BZ" {
		t.Fatalf("unexpected series map: %+v", got)
	}
}

func TestParseBhavcopyRejectsOtherDay(t *testing.T) {
	body := []byte("SYMBOL,SERIES,DATE1,PREV_CLOSE,OPEN_PRICE,HIGH_PRICE,LOW_PRICE,LAST_PRICE,CLOSE_PRICE,AVG_PRICE,TTL_TRD_QNTY\n" +
		"AAA,EQ,13-JAN-2026,10,10,10,10,10,10,10,1\n")
	day := time.Date(2026, 1, 14, 0, 0, 0, 0, time.UTC)
	_, err := ParseBhavcopy(body, day)
	if err == nil || !strings.Contains(err.Error(), "does not match requested 2026-01-14") {
		t.Fatalf("want DATE1 mismatch error, got %v", err)
	}
	if !errors.Is(err, ErrStaleBhavcopy) {
		t.Fatalf("prior-day DATE1 must wrap ErrStaleBhavcopy (NSE holiday/Sunday carry-forward), got %v", err)
	}
	if errors.Is(err, ErrNotPublished) {
		t.Fatalf("prior-day DATE1 must stay distinct from ErrNotPublished, got %v", err)
	}

	// Future DATE1 is archive corruption, not carry-forward or unpublished.
	earlier := time.Date(2026, 1, 12, 0, 0, 0, 0, time.UTC)
	_, errFuture := ParseBhavcopy(body, earlier)
	if errFuture == nil || !strings.Contains(errFuture.Error(), "does not match requested 2026-01-12") {
		t.Fatalf("want future DATE1 mismatch error, got %v", errFuture)
	}
	if errors.Is(errFuture, ErrStaleBhavcopy) || errors.Is(errFuture, ErrNotPublished) {
		t.Fatalf("future DATE1 must not wrap ErrStaleBhavcopy or ErrNotPublished, got %v", errFuture)
	}

	if rows, err := ParseBhavcopy(body, day.AddDate(0, 0, -1)); err != nil || len(rows) != 1 {
		t.Fatalf("matching day: rows=%d err=%v", len(rows), err)
	}
}

func TestBhavcopyCarryForwardIsStaleAndNotCached(t *testing.T) {
	body := "SYMBOL,SERIES,DATE1,PREV_CLOSE,OPEN_PRICE,HIGH_PRICE,LOW_PRICE,LAST_PRICE,CLOSE_PRICE,AVG_PRICE,TTL_TRD_QNTY\n" +
		"AAA,EQ,24-Dec-2026,10,10,10,10,10,10,10,1\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	dir := t.TempDir()
	c := &Client{BaseURL: srv.URL, HomeURL: srv.URL, CacheDir: dir}
	day := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	if _, err := c.Bhavcopy(context.Background(), day); !errors.Is(err, ErrStaleBhavcopy) {
		t.Fatalf("want ErrStaleBhavcopy for holiday carry-forward, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sec_bhavdata_full_25122026.csv")); !os.IsNotExist(err) {
		t.Fatalf("carry-forward file must not be cached, stat err=%v", err)
	}
}

func TestBhavcopyStaleCacheRefetchesFreshSession(t *testing.T) {
	fresh := "SYMBOL,SERIES,DATE1,PREV_CLOSE,OPEN_PRICE,HIGH_PRICE,LOW_PRICE,LAST_PRICE,CLOSE_PRICE,AVG_PRICE,TTL_TRD_QNTY\n" +
		"AAA,EQ,28-Dec-2026,10,11,12,10,11.5,11.5,11,100\n"
	stale := "SYMBOL,SERIES,DATE1,PREV_CLOSE,OPEN_PRICE,HIGH_PRICE,LOW_PRICE,LAST_PRICE,CLOSE_PRICE,AVG_PRICE,TTL_TRD_QNTY\n" +
		"AAA,EQ,24-Dec-2026,10,10,10,10,10,10,10,1\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fresh))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cachePath := filepath.Join(dir, "sec_bhavdata_full_28122026.csv")
	if err := os.WriteFile(cachePath, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	c := &Client{BaseURL: srv.URL, HomeURL: srv.URL, CacheDir: dir}
	day := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	rows, err := c.Bhavcopy(context.Background(), day)
	if err != nil {
		t.Fatalf("expected stale cache to be replaced by fresh fetch, got %v", err)
	}
	if len(rows) != 1 || rows[0].Volume != 100 {
		t.Fatalf("got rows %+v, want fresh row with volume 100", rows)
	}
	gotCache, err := os.ReadFile(cachePath)
	if err != nil || !strings.Contains(string(gotCache), "28-Dec-2026") {
		t.Fatalf("cache was not updated with fresh file: err=%v body=%q", err, string(gotCache))
	}
}
