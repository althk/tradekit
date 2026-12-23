package upstox

import (
	"context"
	"fmt"
	"net/http"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
)

// Holding is a delivery holding. It mirrors zerodha.Holding so callers can
// treat both brokers alike.
type Holding struct {
	Key  domain.InstrumentKey
	ISIN string
	// Quantity is settled stock plus T1 less shares sold today.
	Quantity     int
	AveragePrice money.Money
	LastPrice    money.Money
	// PnL is the unrealised profit against the average price.
	PnL money.Money
	// DayChange is today's move per share.
	DayChange money.Money
}

// Holdings returns the account's delivery holdings.
//
// Rows whose net quantity is zero or less (fully sold today) are dropped.
func (c *Client) Holdings(ctx context.Context) ([]Holding, error) {
	var resp envelope[[]holdingRow]
	err := c.doJSON(ctx, request{
		method: http.MethodGet,
		path:   "/portfolio/long-term-holdings",
		out:    &resp,
		retry:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("upstox: fetching holdings: %w", err)
	}

	out := make([]Holding, 0, len(resp.Data))
	for _, r := range resp.Data {
		qty := holdingQuantity(r)
		if qty <= 0 {
			continue
		}
		out = append(out, Holding{
			Key:          c.keyFromRow(r.Exchange, r.TradingSymbol, r.InstrumentToken),
			ISIN:         r.ISIN,
			Quantity:     qty,
			AveragePrice: paise(r.AveragePrice),
			LastPrice:    paise(r.LastPrice),
			PnL:          paise(r.PnL),
			DayChange:    paise(r.DayChange),
		})
	}
	return out, nil
}
