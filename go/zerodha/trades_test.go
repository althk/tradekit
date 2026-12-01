package zerodha

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
	kiteconnect "github.com/zerodha/gokiteconnect/v4"
	"github.com/zerodha/gokiteconnect/v4/models"
)

func kiteTrade(id, side string) kiteconnect.Trade {
	return kiteconnect.Trade{
		TradeID: id, OrderID: "O1", TradingSymbol: "INFY", Exchange: "NSE",
		TransactionType: side, Quantity: 5, AveragePrice: 1500.55, Product: "CNC",
		FillTimestamp: models.Time{Time: time.Date(2024, 5, 6, 10, 15, 0, 0, istLocation())},
	}
}

func TestFillFromTradeMaps(t *testing.T) {
	got, err := fillFromTrade(kiteTrade("T1", "BUY"))
	if err != nil {
		t.Fatal(err)
	}
	want := Fill{
		TradeID: "T1", OrderID: "O1",
		Key:  domain.InstrumentKey{Exchange: "NSE", Symbol: "INFY"},
		Side: domain.Buy, Quantity: 5, Price: money.MustParse("1500.55"),
		ExecutedAt: time.Date(2024, 5, 6, 10, 15, 0, 0, istLocation()), Product: domain.CNC,
	}
	if got.ISIN != "" || !got.ExecutedAt.Equal(want.ExecutedAt) {
		t.Fatalf("got %+v", got)
	}
	got.ExecutedAt = want.ExecutedAt
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if s, _ := fillFromTrade(kiteTrade("T2", "sell")); s.Side != domain.Sell {
		t.Errorf("sell side = %v", s.Side)
	}
}

func TestFillFromTradeFallsBackToExchangeTimestampInIST(t *testing.T) {
	tr := kiteTrade("T1", "BUY")
	tr.FillTimestamp = models.Time{}
	tr.ExchangeTimestamp = models.Time{Time: time.Date(2024, 5, 6, 4, 45, 0, 0, time.UTC)}
	got, err := fillFromTrade(tr)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExecutedAt.Location() != istLocation() || got.ExecutedAt.Hour() != 10 || got.ExecutedAt.Minute() != 15 {
		t.Errorf("ExecutedAt = %v", got.ExecutedAt)
	}
	tr.ExchangeTimestamp = models.Time{}
	if _, err := fillFromTrade(tr); err == nil {
		t.Error("no timestamps: want error")
	}
}

func TestFillFromTradeRejectsBadRows(t *testing.T) {
	mut := map[string]func(*kiteconnect.Trade){
		"bad side":     func(t *kiteconnect.Trade) { t.TransactionType = "HOLD" },
		"empty side":   func(t *kiteconnect.Trade) { t.TransactionType = "" },
		"empty id":     func(t *kiteconnect.Trade) { t.TradeID = " " },
		"empty symbol": func(t *kiteconnect.Trade) { t.TradingSymbol = "" },
		"zero qty":     func(t *kiteconnect.Trade) { t.Quantity = 0 },
		"frac qty":     func(t *kiteconnect.Trade) { t.Quantity = 2.5 },
		"zero price":   func(t *kiteconnect.Trade) { t.AveragePrice = 0 },
	}
	for name, m := range mut {
		tr := kiteTrade("T1", "BUY")
		m(&tr)
		if _, err := fillFromTrade(tr); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestDayTradesOverHTTP(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		b := body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(b))
	}))
	defer srv.Close()

	c, err := New(Options{APIKey: "k", AccessToken: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c.Kite().SetBaseURI(srv.URL)

	body = `{"status":"success","data":[
	 {"trade_id":"T1","order_id":"O1","exchange":"NSE","tradingsymbol":"INFY","transaction_type":"BUY","quantity":5,"average_price":1500.55,"product":"CNC","fill_timestamp":"2024-05-06 10:15:00","exchange_timestamp":"2024-05-06 10:15:00"},
	 {"trade_id":"T2","order_id":"O2","exchange":"NSE","tradingsymbol":"TCS","transaction_type":"SELL","quantity":2,"average_price":3000,"product":"MIS","fill_timestamp":"2024-05-06 11:00:00"}]}`
	got, err := c.DayTrades(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "/trades" {
		t.Errorf("paths = %v", paths)
	}
	if len(got) != 2 || got[0].TradeID != "T1" || got[0].Price != money.MustParse("1500.55") ||
		got[1].Side != domain.Sell || got[1].Product != domain.MIS || got[1].Key.Symbol != "TCS" {
		t.Fatalf("got %+v", got)
	}
	if h := got[0].ExecutedAt; h.Hour() != 10 || h.Location() != istLocation() {
		t.Errorf("ExecutedAt = %v", h)
	}

	body = `{"status":"success","data":[{"trade_id":"T3","tradingsymbol":"X","transaction_type":"???","quantity":1,"average_price":1,"fill_timestamp":"2024-05-06 11:00:00"}]}`
	if _, err := c.DayTrades(context.Background()); err == nil {
		t.Error("bad transaction type must error")
	}
}
