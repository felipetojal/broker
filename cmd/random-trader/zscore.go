package main

import (
	"fmt"
	"math"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
)

const (
	zScoreMode      = "zscore"
	zScoreLookback  = 60
	zScoreThreshold = -1.5
	zScoreHold      = 10 * time.Second
	zScoreQuoteAge  = 2 * time.Second
)

type zScorePosition struct {
	BuyOrderID string    `json:"buy_order_id"`
	BuyTradeID string    `json:"buy_trade_id"`
	BuyPrice   int64     `json:"buy_price"`
	BoughtAt   time.Time `json:"bought_at"`
	EntryZ     float64   `json:"entry_z"`
}

type zScoreRoundTrip struct {
	zScorePosition
	SellOrderID string    `json:"sell_order_id"`
	SellTradeID string    `json:"sell_trade_id"`
	SellPrice   int64     `json:"sell_price"`
	SoldAt      time.Time `json:"sold_at"`
	PnL         int64     `json:"pnl_centavos"`
}

type zScoreCrossing struct {
	At         time.Time `json:"at"`
	Z          float64   `json:"z"`
	Ask        *int64    `json:"observed_ask,omitempty"`
	BuyLimit   int64     `json:"buy_limit,omitempty"`
	BuyOrderID string    `json:"buy_order_id,omitempty"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason,omitempty"`
}

type zScoreResults struct {
	EntryOffset     int64             `json:"entry_offset_centavos"`
	CrossingLog     []*zScoreCrossing `json:"crossing_log"`
	LookbackSeconds int               `json:"lookback_seconds"`
	Threshold       float64           `json:"threshold"`
	HoldSeconds     int               `json:"hold_seconds"`
	Agent           string            `json:"agent"`
	ValidZScores    int               `json:"valid_z_scores"`
	Crossings       int               `json:"crossings"`
	Blocked         int               `json:"blocked_by_position_or_order"`
	OpenPosition    *zScorePosition   `json:"open_position"`
	RoundTrips      []zScoreRoundTrip `json:"round_trips"`
	RealizedPnL     int64             `json:"realized_pnl_centavos"`
}

type zScoreTrader struct {
	results       zScoreResults
	quote         MarketSample
	second        time.Time
	mids          []float64
	z             float64
	previousValid bool
	crossed       bool
	pending       string
	entry         *zScoreCrossing
}

func newZScoreTrader(agent string, entryOffset int64) *zScoreTrader {
	return &zScoreTrader{
		results: zScoreResults{
			Agent: agent, LookbackSeconds: zScoreLookback, Threshold: zScoreThreshold,
			HoldSeconds: int(zScoreHold / time.Second), RoundTrips: []zScoreRoundTrip{},
			EntryOffset: entryOffset, CrossingLog: []*zScoreCrossing{},
		},
		mids: make([]float64, 0, zScoreLookback),
	}
}

func (s *zScoreTrader) observe(quote MarketSample) {
	s.quote = quote
	s.crossed = false
	at := quote.ObservedAt
	if at.IsZero() {
		at = quote.ReceivedAt
	}
	second := at.Truncate(time.Second)
	if !second.After(s.second) {
		return
	}
	validMid := quote.Available && quote.CollectionError == "" && quote.MidPrice != nil
	if second.Sub(s.second) != time.Second || !validMid {
		s.mids = s.mids[:0]
		s.previousValid = false
	}
	s.second = second
	if !validMid {
		return
	}

	mid := *quote.MidPrice
	if len(s.mids) == zScoreLookback {
		var mean, squared float64
		for i, past := range s.mids {
			delta := past - mean
			mean += delta / float64(i+1)
			squared += delta * (past - mean)
		}
		stdDev := math.Sqrt(squared / float64(zScoreLookback-1))
		if stdDev > 0 {
			z := (mid - mean) / stdDev
			s.crossed = s.previousValid && s.z >= zScoreThreshold && z < zScoreThreshold
			s.z = z
			s.results.ValidZScores++
		}
		s.previousValid = stdDev > 0
		copy(s.mids, s.mids[1:])
		s.mids = s.mids[:zScoreLookback-1]
	}
	s.mids = append(s.mids, mid)
}

// Cancellation becomes terminal in the ledger only after reconciliation.
func (s *zScoreTrader) refreshPending(l *rt.Ledger) {
	if s.pending == "" {
		return
	}
	order := l.Orders[s.pending]
	if order.State != "rejected" && order.State != "canceled" {
		return
	}
	if order.Side == 1 {
		s.entry.Outcome = "entry_" + order.State
		s.entry = nil
	}
	s.pending = ""
}

func (s *zScoreTrader) Decide(l *rt.Ledger, user, ticker, id string, now time.Time) (rt.Order, string) {
	s.refreshPending(l)
	position := s.results.OpenPosition
	var crossing *zScoreCrossing
	if s.crossed {
		s.crossed = false
		crossing = &zScoreCrossing{At: now.UTC(), Z: s.z, Ask: s.quote.Ask}
		switch {
		case position != nil:
			crossing.Outcome = "blocked_position"
			s.results.Blocked++
		case s.pending != "":
			crossing.Outcome = "blocked_pending_entry"
			s.results.Blocked++
		default:
			crossing.Outcome = "quote_unavailable"
		}
		s.results.CrossingLog = append(s.results.CrossingLog, crossing)
		s.results.Crossings = len(s.results.CrossingLog)
	}
	if s.pending != "" {
		return rt.Order{}, "aguardar: ordem de reversão pendente"
	}

	if !s.quote.Available || s.quote.CollectionError != "" || s.quote.ReceivedAt.IsZero() || now.Sub(s.quote.ReceivedAt) > zScoreQuoteAge {
		return rt.Order{}, "aguardar: snapshot indisponível ou antigo"
	}
	order := rt.Order{ID: id, User: user, Ticker: ticker, Quantity: 1}
	var reason string
	if position == nil {
		if crossing == nil || s.quote.Ask == nil {
			return rt.Order{}, "aguardar: cruzamento de -1,5 e ask válido"
		}
		if *s.quote.Ask > math.MaxInt64-s.results.EntryOffset {
			crossing.Outcome = "entry_not_submitted"
			crossing.Reason = "preço limite excede o máximo representável"
			return rt.Order{}, "aguardar: " + crossing.Reason
		}
		order.Side, order.Price = 1, *s.quote.Ask+s.results.EntryOffset
		crossing.BuyLimit = order.Price
		reason = fmt.Sprintf("entrada: cruzou -1,5 para baixo; z=%.4f", s.z)
	} else {
		if s.quote.ReceivedAt.Before(position.BoughtAt.Add(zScoreHold)) || s.quote.Bid == nil {
			return rt.Order{}, "aguardar: 10s desde a confirmação da compra e bid válido"
		}
		order.Side, order.Price = 2, *s.quote.Bid
		reason = "saída: 10s desde a confirmação da compra e bid válido"
	}
	if err := l.Add(order, now); err != nil {
		if order.Side == 1 {
			crossing.Outcome = "entry_not_submitted"
			crossing.Reason = err.Error()
		}
		return rt.Order{}, "aguardar: " + err.Error()
	}
	s.pending = id
	if order.Side == 1 {
		crossing.BuyOrderID = id
		crossing.Outcome = "entry_pending"
		s.entry = crossing
	}
	return order, reason
}

// The runner calls this once for each trade applied by the ledger, including
// confirmations recovered from the database.
func (s *zScoreTrader) confirm(t rt.Trade, now time.Time) {
	if s.pending == "" {
		return
	}
	if t.Buyer == s.results.Agent && t.BuyOrder == s.pending {
		s.results.OpenPosition = &zScorePosition{
			BuyOrderID: t.BuyOrder, BuyTradeID: t.ID, BuyPrice: t.Price, BoughtAt: now, EntryZ: s.entry.Z,
		}
		s.entry.Outcome = "position_open"
		s.pending = ""
	} else if t.Seller == s.results.Agent && t.SellOrder == s.pending {
		position := s.results.OpenPosition
		pnl := t.Price - position.BuyPrice
		s.results.RoundTrips = append(s.results.RoundTrips, zScoreRoundTrip{
			zScorePosition: *position, SellOrderID: t.SellOrder, SellTradeID: t.ID,
			SellPrice: t.Price, SoldAt: now, PnL: pnl,
		})
		s.results.RealizedPnL += pnl
		s.results.OpenPosition = nil
		s.entry.Outcome = "closed"
		s.entry = nil
		s.pending = ""
	}
}
