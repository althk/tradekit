package zerodha

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
	kiteconnect "github.com/zerodha/gokiteconnect/v4"
)

// Fill is one executed trade. It mirrors upstox.Fill; the two are separate
// types because the adapters are separate modules.
type Fill struct {
	TradeID string
	OrderID string
	Key     domain.InstrumentKey
	// ISIN is empty: Kite's trades endpoint does not return it. Callers
	// resolve it from the instrument list.
	ISIN string
	Side domain.Side
	// Quantity is in shares.
	Quantity int
	// Price is the per-share execution price.
	Price money.Money
	// ExecutedAt is the fill time in IST.
	ExecutedAt time.Time
	Product    domain.Product
}

// DayTrades returns today's executed trades. Kite exposes no earlier history
// through this endpoint. No product filtering is applied.
func (c *Client) DayTrades(ctx context.Context) ([]Fill, error) {
	var trades kiteconnect.Trades
	err := c.call(ctx, func() error {
		var err error
		trades, err = c.kite.GetTrades()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("zerodha: fetching day trades: %w", err)
	}
	out := make([]Fill, 0, len(trades))
	for _, t := range trades {
		f, err := fillFromTrade(t)
		if err != nil {
			return nil, fmt.Errorf("zerodha: day trades: %w", err)
		}
		out = append(out, f)
	}
	return out, nil
}

// fillFromTrade validates and maps one Kite trade.
func fillFromTrade(t kiteconnect.Trade) (Fill, error) {
	if strings.TrimSpace(t.TradeID) == "" {
		return Fill{}, fmt.Errorf("trade with empty trade_id (order %q)", t.OrderID)
	}
	if strings.TrimSpace(t.TradingSymbol) == "" {
		return Fill{}, fmt.Errorf("trade %q: empty tradingsymbol", t.TradeID)
	}
	var side domain.Side
	switch strings.ToUpper(strings.TrimSpace(t.TransactionType)) {
	case transactionTypeBuy:
		side = domain.Buy
	case transactionTypeSell:
		side = domain.Sell
	default:
		return Fill{}, fmt.Errorf("trade %q: unknown transaction_type %q", t.TradeID, t.TransactionType)
	}
	if t.Quantity <= 0 || t.Quantity != math.Trunc(t.Quantity) || t.Quantity > math.MaxInt32 {
		return Fill{}, fmt.Errorf("trade %q: invalid quantity %v", t.TradeID, t.Quantity)
	}
	if t.AveragePrice <= 0 {
		return Fill{}, fmt.Errorf("trade %q: non-positive average_price %v", t.TradeID, t.AveragePrice)
	}
	ts := t.FillTimestamp.Time
	if ts.IsZero() {
		ts = t.ExchangeTimestamp.Time
	}
	if ts.IsZero() {
		return Fill{}, fmt.Errorf("trade %q: no fill_timestamp or exchange_timestamp", t.TradeID)
	}
	return Fill{
		TradeID:    t.TradeID,
		OrderID:    t.OrderID,
		Key:        domain.InstrumentKey{Exchange: t.Exchange, Symbol: t.TradingSymbol},
		Side:       side,
		Quantity:   int(t.Quantity),
		Price:      paise(t.AveragePrice),
		ExecutedAt: ts.In(istLocation()),
		Product:    fromProduct(t.Product),
	}, nil
}
