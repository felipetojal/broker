// Package priceaction implements rules over prices already observed by the
// runner. All state is owned by its single event loop, like the local ledger.
package priceaction

import (
	"fmt"
	"math"
	"math/big"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
)

const Reversion = "reversion"
const Momentum = "momentum"

type observation struct {
	at    time.Time
	price int64
}
type Market struct {
	points    []observation
	started   time.Time
	lastTrade time.Time
	sequence  uint64
	retention time.Duration
}

func NewMarket(reference int64, now time.Time, lookback time.Duration) *Market {
	return &Market{points: []observation{{now, reference}}, started: now, retention: lookback}
}

// Observe is called only once per new, non-obsolete trade. Timer ticks and
// duplicate broadcasts do not create new information or reset price freshness.
func (m *Market) Observe(now time.Time, price int64) error {
	if price <= 0 {
		return fmt.Errorf("preço observado inválido")
	}
	if now.Before(m.points[len(m.points)-1].at) {
		return fmt.Errorf("observação fora da ordem temporal")
	}
	m.points = append(m.points, observation{now, price})
	m.lastTrade = now
	m.sequence++
	cutoff := now.Add(-m.retention)
	i := 0
	for i+1 < len(m.points) && !m.points[i+1].at.After(cutoff) {
		i++
	}
	if i > 0 {
		copy(m.points, m.points[i:])
		m.points = m.points[:len(m.points)-i]
	}
	return nil
}
func (m *Market) window(now time.Time, lookback, maxAge time.Duration) (base, current int64, reason string) {
	current = m.points[len(m.points)-1].price
	if now.Sub(m.started) < lookback {
		return 0, current, "aquecimento da janela de observação"
	}
	if m.sequence == 0 {
		return 0, current, "nenhum trade observado; preço inicial não é um sinal"
	}
	if now.Sub(m.lastTrade) > maxAge {
		return 0, current, "preço sem novos trades observados; sinal expirado"
	}
	cutoff := now.Add(-lookback)
	for _, p := range m.points {
		if p.at.After(cutoff) {
			break
		}
		base = p.price
	}
	if base <= 0 {
		return 0, current, "sem preço de referência para a janela"
	}
	return base, current, ""
}

type Config struct {
	Mode                            string
	Lookback, Cooldown, MaxPriceAge time.Duration
	ThresholdBPS                    int64 // 100 basis points = 1 percent.
	Quantity, PriceOffset           int64
	MaxOpen                         int
}
type Strategy struct {
	market       *Market
	cfg          Config
	lastOrder    time.Time
	lastSequence uint64
	info         rt.DecisionInfo
}

func New(m *Market, c Config) (*Strategy, error) {
	if m == nil || (c.Mode != Reversion && c.Mode != Momentum) || c.Lookback <= 0 || c.Lookback > m.retention || c.Cooldown < 0 || c.MaxPriceAge <= 0 || c.ThresholdBPS < 1 || c.ThresholdBPS > 10000 || c.Quantity <= 0 || c.PriceOffset < 0 || c.MaxOpen <= 0 {
		return nil, fmt.Errorf("configuração de estratégia de preço inválida")
	}
	return &Strategy{market: m, cfg: c}, nil
}
func (s *Strategy) DecisionInfo() rt.DecisionInfo { return s.info }
func (s *Strategy) Decide(l *rt.Ledger, user, ticker, id string, now time.Time) (rt.Order, string) {
	base, price, reason := s.market.window(now, s.cfg.Lookback, s.cfg.MaxPriceAge)
	s.info = rt.DecisionInfo{Strategy: s.cfg.Mode, Baseline: base, Observed: price, ThresholdPct: float64(s.cfg.ThresholdBPS) / 100, WindowSeconds: s.cfg.Lookback.Seconds(), Signal: "wait"}
	s.info.WindowReady = reason == ""
	if reason != "" {
		return rt.Order{}, "aguardar: " + reason
	}
	s.info.ChangePct = (float64(price) - float64(base)) / float64(base) * 100
	if l.OpenCount(user) >= s.cfg.MaxOpen {
		return rt.Order{}, "aguardar: limite de ordens abertas"
	}
	if !s.lastOrder.IsZero() && now.Sub(s.lastOrder) < s.cfg.Cooldown {
		return rt.Order{}, "aguardar: cooldown após envio anterior"
	}
	if s.lastSequence == s.market.sequence {
		return rt.Order{}, "aguardar: sinal já utilizado; precisa de novo trade"
	}
	delta := price - base
	absolute := delta
	if absolute < 0 {
		absolute = -absolute
	}
	// Exact integer threshold comparison, including int64 values near MaxInt64.
	var lhs, rhs big.Int
	lhs.Mul(big.NewInt(absolute), big.NewInt(10000))
	rhs.Mul(big.NewInt(base), big.NewInt(s.cfg.ThresholdBPS))
	if delta == 0 || lhs.Cmp(&rhs) < 0 {
		return rt.Order{}, "aguardar: variação abaixo do percentual configurado"
	}
	side := 1 // reversion: falling -> buy; rising -> sell.
	if delta > 0 {
		side = 2
	}
	if s.cfg.Mode == Momentum {
		side = 3 - side
	}
	limit := price
	if side == 1 {
		if limit > math.MaxInt64-s.cfg.PriceOffset {
			return rt.Order{}, "aguardar: preço excede int64"
		}
		limit += s.cfg.PriceOffset
		s.info.Signal = "buy"
	} else {
		limit -= s.cfg.PriceOffset
		if limit < 1 {
			limit = 1
		}
		s.info.Signal = "sell"
	}
	cash, stock := l.Available(user)
	max := stock
	if side == 1 {
		max = cash / limit
	}
	qty := s.cfg.Quantity
	if qty > max {
		qty = max
	}
	if qty <= 0 {
		return rt.Order{}, "aguardar: recursos disponíveis insuficientes para o sinal"
	}
	o := rt.Order{ID: id, User: user, Ticker: ticker, Side: side, Price: limit, Quantity: qty}
	if err := l.Add(o, now); err != nil {
		return rt.Order{}, "aguardar: " + err.Error()
	}
	s.lastOrder = now
	s.lastSequence = s.market.sequence
	return o, fmt.Sprintf("%s: variação=%+.4f%% na janela de %s; limiar=%.2f%%; referência=%d; observado=%d", s.cfg.Mode, s.info.ChangePct, s.cfg.Lookback, s.info.ThresholdPct, base, price)
}
