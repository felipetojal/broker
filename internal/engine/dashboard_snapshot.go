package engine

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// DashboardLevel aggregates active orders at exactly the same price.
// It deliberately excludes participant and order identities.
type DashboardLevel struct {
	Price    int64 `json:"price"`
	Quantity int64 `json:"quantity"`
	Orders   int   `json:"orders"`
}

type DashboardSnapshot struct {
	Ticker     string           `json:"ticker"`
	ObservedAt time.Time        `json:"observed_at"`
	HasBook    bool             `json:"has_book"`
	Bids       []DashboardLevel `json:"bids"`
	Asks       []DashboardLevel `json:"asks"`
	Bid        *int64           `json:"bid"`
	Ask        *int64           `json:"ask"`
	Spread     *int64           `json:"spread"`
	MidPrice   *float64         `json:"mid_price"`
	Truncated  bool             `json:"truncated"`
}

// DashboardSnapshot returns independent values under the same mutex used by
// admission, matching and cancellation. Lazy-deleted heap tops are not quotes.
func (ex *Exchange) DashboardSnapshot(ticker string, limit int) (DashboardSnapshot, error) {
	if limit < 1 || limit > 50 {
		return DashboardSnapshot{}, fmt.Errorf("limite de níveis inválido")
	}
	s := DashboardSnapshot{Ticker: ticker, Bids: []DashboardLevel{}, Asks: []DashboardLevel{}}
	book, exists := ex.GetBook(ticker)
	if !exists {
		s.ObservedAt = time.Now().UTC()
		return s, nil
	}
	book.mu.Lock()
	defer book.mu.Unlock()
	s.ObservedAt = time.Now().UTC()
	s.HasBook = true
	buys, sells := map[int64]DashboardLevel{}, map[int64]DashboardLevel{}
	for _, o := range book.Orders {
		if o == nil || o.IsCanceled || o.Quantity <= 0 || o.Price <= 0 {
			continue
		}
		levels := buys
		if o.OrderSide == Sell {
			levels = sells
		} else if o.OrderSide != Buy {
			continue
		}
		level := levels[o.Price]
		if o.Quantity > math.MaxInt64-level.Quantity {
			return DashboardSnapshot{}, fmt.Errorf("quantidade agregada excede int64")
		}
		level.Price = o.Price
		level.Quantity += o.Quantity
		level.Orders++
		levels[o.Price] = level
	}
	for _, v := range buys {
		s.Bids = append(s.Bids, v)
	}
	for _, v := range sells {
		s.Asks = append(s.Asks, v)
	}
	sort.Slice(s.Bids, func(i, j int) bool { return s.Bids[i].Price > s.Bids[j].Price })
	sort.Slice(s.Asks, func(i, j int) bool { return s.Asks[i].Price < s.Asks[j].Price })
	if len(s.Bids) > 0 {
		p := s.Bids[0].Price
		s.Bid = &p
	}
	if len(s.Asks) > 0 {
		p := s.Asks[0].Price
		s.Ask = &p
	}
	if s.Bid != nil && s.Ask != nil {
		spread := *s.Ask - *s.Bid
		mid := float64(*s.Ask)/2 + float64(*s.Bid)/2
		s.Spread = &spread
		s.MidPrice = &mid
	}
	s.Truncated = len(s.Bids) > limit || len(s.Asks) > limit
	if len(s.Bids) > limit {
		s.Bids = s.Bids[:limit]
	}
	if len(s.Asks) > limit {
		s.Asks = s.Asks[:limit]
	}
	return s, nil
}
