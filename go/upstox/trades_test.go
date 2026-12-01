package upstox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
)

func tradeJSON(id int, side string) string {
	return fmt.Sprintf(`{"exchange":"NSE","symbol":"RELIANCE","isin":"INE002A01018","trade_id":"T%d","trade_date":"2024-05-06","quantity":3,"amount":7201.5,"buy_average":2400.5,"sell_average":0,"transaction_type":"%s"}`, id, side)
}

func TestHistoricalTradesMapsFill(t *testing.T) {
	var gotQ map[string][]string
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQ = r.URL.Path, r.URL.Query()
		_, _ = w.Write([]byte(`{"status":"success","data":{"trade_history":[` + tradeJSON(1, "BUY") + `,
		{"exchange":"BSE","symbol":"INFY","isin":"INE009A01021","trade_id":"T2","trade_date":"2024-05-07","quantity":2,"amount":3001,"buy_average":0,"sell_average":1500.5,"transaction_type":"SELL"}]}}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	loc := istLocation()
	got, err := c.HistoricalTrades(context.Background(), "EQ",
		time.Date(2024, 5, 1, 0, 0, 0, 0, loc), time.Date(2024, 5, 31, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/charges/historical-trades" || gotQ["segment"][0] != "EQ" ||
		gotQ["start_date"][0] != "2024-05-01" || gotQ["end_date"][0] != "2024-05-31" ||
		gotQ["page_number"][0] != "1" || gotQ["page_size"][0] != "100" {
		t.Errorf("bad request %s %v", gotPath, gotQ)
	}
	want := Fill{
		TradeID:    "T1",
		Key:        domain.InstrumentKey{Exchange: "NSE", Symbol: "RELIANCE"},
		ISIN:       "INE002A01018",
		Side:       domain.Buy,
		Quantity:   3,
		Price:      money.MustParse("2400.50"),
		ExecutedAt: time.Date(2024, 5, 6, 15, 30, 0, 0, loc),
	}
	if len(got) != 2 || got[0] != want {
		t.Fatalf("got %+v", got)
	}
	if got[1].Side != domain.Sell || got[1].Price != money.MustParse("1500.50") || got[1].Key.Exchange != "BSE" {
		t.Errorf("sell row = %+v", got[1])
	}
}

func TestHistoricalTradesPages(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := strconv.Atoi(r.URL.Query().Get("page_number"))
		pages = append(pages, strconv.Itoa(p))
		n := 100
		if p == 3 {
			n = 7
		}
		rows := make([]string, n)
		for i := range rows {
			rows[i] = tradeJSON(p*1000+i, "BUY")
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"trade_history":[` + strings.Join(rows, ",") + `]}}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	loc := istLocation()
	got, err := c.HistoricalTrades(context.Background(), "EQ",
		time.Date(2024, 5, 1, 0, 0, 0, 0, loc), time.Date(2024, 5, 31, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 207 || strings.Join(pages, ",") != "1,2,3" {
		t.Errorf("got %d fills, pages %v", len(got), pages)
	}
}

func TestHistoricalTradesSplitsByFinancialYear(t *testing.T) {
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, _ := time.Parse(time.DateOnly, r.URL.Query().Get("start_date"))
		e, _ := time.Parse(time.DateOnly, r.URL.Query().Get("end_date"))
		mu.Lock()
		ranges = append(ranges, s.Format(time.DateOnly)+".."+e.Format(time.DateOnly))
		mu.Unlock()
		if e.Sub(s) > 366*24*time.Hour {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","errors":[{"errorCode":"UDAPI1","message":"range too long"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"trade_history":[` + tradeJSON(len(ranges), "BUY") + `]}}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	loc := istLocation()
	got, err := c.HistoricalTrades(context.Background(), "EQ",
		time.Date(2022, 6, 15, 0, 0, 0, 0, loc), time.Date(2024, 5, 20, 0, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	want := "2022-06-15..2023-03-31,2023-04-01..2024-03-31,2024-04-01..2024-05-20"
	if strings.Join(ranges, ",") != want || len(got) != 3 {
		t.Errorf("ranges %v, fills %d", ranges, len(got))
	}
}

func TestHistoricalTradesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"trade_history":[{"trade_id":"X","trade_date":"bad","quantity":1}]}}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	loc := istLocation()
	d := time.Date(2024, 5, 1, 0, 0, 0, 0, loc)
	if _, err := c.HistoricalTrades(context.Background(), "EQ", d, d); err == nil {
		t.Error("want error for bad trade_date")
	}
	if _, err := c.HistoricalTrades(context.Background(), "EQ", d, d.AddDate(0, 0, -1)); err == nil {
		t.Error("want error for reversed range")
	}
}
