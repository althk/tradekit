package upstox

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/althk/tradekit/go/core/domain"
	"github.com/althk/tradekit/go/core/money"
)

const (
	tradesPageSize = 100
	// tradesMaxPages bounds paging per window so a server that never returns a
	// short page cannot loop forever.
	tradesMaxPages = 1000
)

// Fill is one executed trade. It mirrors zerodha.Fill; the two are separate
// types because the adapters are separate modules.
type Fill struct {
	TradeID string
	// OrderID is empty: the historical-trades endpoint does not return it.
	OrderID string
	Key     domain.InstrumentKey
	ISIN    string
	Side    domain.Side
	// Quantity is in shares.
	Quantity int
	// Price is the per-share execution price.
	Price money.Money
	// ExecutedAt is 15:30 IST on the trade date: the endpoint returns a date
	// with no time of day.
	ExecutedAt time.Time
	// Product is empty: the endpoint does not report it. Callers that need
	// delivery only must filter by other means.
	Product domain.Product
}

// HistoricalTrades returns the executed trades of one segment ("EQ") between
// from and to, inclusive, by IST calendar date.
//
// Upstox limits a query to one financial year, so the range is always split
// into Apr-Mar windows and each window is paged until a short page. Rows are
// returned in the order the API gives them, window by window. No product
// filtering is applied.
func (c *Client) HistoricalTrades(ctx context.Context, segment string, from, to time.Time) ([]Fill, error) {
	loc := istLocation()
	start := dateOf(from.In(loc))
	end := dateOf(to.In(loc))
	if end.Before(start) {
		return nil, fmt.Errorf("upstox: historical trades: to %s is before from %s",
			end.Format(time.DateOnly), start.Format(time.DateOnly))
	}

	var out []Fill
	for ws := start; !ws.After(end); {
		we := fyEnd(ws, loc)
		if we.After(end) {
			we = end
		}
		fills, err := c.tradesWindow(ctx, segment, ws, we)
		if err != nil {
			return nil, err
		}
		out = append(out, fills...)
		ws = we.AddDate(0, 0, 1)
	}
	return out, nil
}

// fyEnd returns 31 March ending the financial year that contains d.
func fyEnd(d time.Time, loc *time.Location) time.Time {
	y := d.Year()
	if d.Month() >= time.April {
		y++
	}
	return time.Date(y, time.March, 31, 0, 0, 0, 0, loc)
}

func (c *Client) tradesWindow(ctx context.Context, segment string, from, to time.Time) ([]Fill, error) {
	var out []Fill
	for page := 1; page <= tradesMaxPages; page++ {
		q := url.Values{}
		q.Set("segment", segment)
		q.Set("start_date", from.Format(time.DateOnly))
		q.Set("end_date", to.Format(time.DateOnly))
		q.Set("page_number", strconv.Itoa(page))
		q.Set("page_size", strconv.Itoa(tradesPageSize))

		var resp envelope[tradePage]
		err := c.doJSON(ctx, request{
			method: http.MethodGet,
			path:   "/charges/historical-trades",
			query:  q,
			out:    &resp,
			retry:  true,
		})
		if err != nil {
			return nil, fmt.Errorf("upstox: fetching historical trades %s..%s page %d: %w",
				q.Get("start_date"), q.Get("end_date"), page, err)
		}
		for _, r := range resp.Data.TradeHistory {
			f, err := c.fillFromTrade(r)
			if err != nil {
				return nil, fmt.Errorf("upstox: historical trades: %w", err)
			}
			out = append(out, f)
		}
		if len(resp.Data.TradeHistory) < tradesPageSize {
			return out, nil
		}
	}
	return nil, fmt.Errorf("upstox: historical trades %s..%s: exceeded %d pages", from.Format(time.DateOnly), to.Format(time.DateOnly), tradesMaxPages)
}
