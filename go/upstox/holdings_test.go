package upstox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
	"github.com/althk/tradekit/go/core/ports"
)

func TestHoldingsMapsRowsAndCountsT1(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"status":"success","data":[
			{"isin":"INE002A01018","trading_symbol":"RELIANCE","exchange":"NSE","instrument_token":"NSE_EQ|INE002A01018",
			 "quantity":10,"t1_quantity":5,"used_quantity":0,"average_price":2400.50,"last_price":2500.25,"pnl":1496.25,"day_change":12.35},
			{"isin":"INE009A01021","trading_symbol":"INFY","exchange":"BSE","instrument_token":"BSE_EQ|INE009A01021",
			 "quantity":20,"t1_quantity":0,"used_quantity":4,"average_price":1500,"last_price":1490,"pnl":-160,"day_change":-5}]}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)

	got, err := c.Holdings(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotPath != "/portfolio/long-term-holdings" || gotAuth != "Bearer token" {
		t.Errorf("wrong request: %s auth=%q", gotPath, gotAuth)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 holdings, got %d", len(got))
	}
	want := Holding{
		Key:          domain.InstrumentKey{Exchange: "NSE", Symbol: "RELIANCE"},
		ISIN:         "INE002A01018",
		Quantity:     15,
		AveragePrice: money.MustParse("2400.50"),
		LastPrice:    money.MustParse("2500.25"),
		PnL:          money.MustParse("1496.25"),
		DayChange:    money.MustParse("12.35"),
	}
	if got[0] != want {
		t.Errorf("holding 0 = %+v, want %+v", got[0], want)
	}
	if got[1].Quantity != 16 || got[1].Key.Exchange != "BSE" || got[1].ISIN != "INE009A01021" {
		t.Errorf("holding 1 = %+v", got[1])
	}
}

func TestHoldingsExcludesFullySoldToday(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":[
			{"isin":"INE002A01018","trading_symbol":"RELIANCE","exchange":"NSE","quantity":10,"t1_quantity":0,"used_quantity":10,"average_price":1,"last_price":1}]}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	got, err := c.Holdings(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("fully sold holding must be excluded, got %+v", got)
	}
}

func TestHoldingsUnauthorizedIsTokenExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"errorCode":"UDAPI100050","message":"Invalid token"}]}`))
	}))
	defer srv.Close()
	c, _ := newTestClient(t, srv)
	_, err := c.Holdings(context.Background())
	if !errors.Is(err, ports.ErrTokenExpired) {
		t.Fatalf("want ports.ErrTokenExpired, got %v", err)
	}
}
