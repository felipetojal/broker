package main

import (
	"math"
	"slices"
	"sync"
	"time"
)

type pendingOrder struct {
	sent     time.Time
	answered bool
}

type metrics struct {
	mu                                    sync.Mutex
	orders                                map[string]*pendingOrder
	trades                                map[string]bool
	response, trading                     []float64
	accepted, rejected, disconnects, errs int
	reasons                               map[string]int
	lastReply, lastTrade, activity        time.Time
}

func newMetrics() *metrics {
	return &metrics{orders: map[string]*pendingOrder{}, trades: map[string]bool{}, reasons: map[string]int{}, activity: time.Now()}
}

func millis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (m *metrics) sent(id string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.orders[id] = &pendingOrder{sent: at}
}

func (m *metrics) unsent(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.orders, id)
	m.errs++
	m.reasons["falha de envio: "+err.Error()]++
}

// reply registra a primeira resposta de uma ordem enviada neste cenário.
func (m *metrics) reply(id string, accepted bool, reason string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.orders[id]
	if o == nil || o.answered {
		return
	}
	o.answered = true
	m.response = append(m.response, millis(at.Sub(o.sent)))
	if accepted {
		m.accepted++
	} else {
		m.rejected++
		m.reasons[reason]++
	}
	m.lastReply, m.activity = at, at
}

// trade conta cada negócio uma vez, no primeiro cliente que o receber. O tempo
// parte do envio da ordem que chegou por último, a que provocou o negócio.
func (m *metrics) trade(id, buy, sell string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.trades[id] {
		return
	}
	b, s := m.orders[buy], m.orders[sell]
	if b == nil || s == nil {
		return
	}
	m.trades[id] = true
	last := b.sent
	if s.sent.After(last) {
		last = s.sent
	}
	m.trading = append(m.trading, millis(at.Sub(last)))
	m.lastTrade, m.activity = at, at
}

func (m *metrics) disconnected(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disconnects++
	m.reasons["conexão encerrada: "+err.Error()]++
}

func (m *metrics) unanswered() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.orders) - m.accepted - m.rejected
}

func (m *metrics) lastActivity() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activity
}

// Distribution resume latências em milissegundos.
type Distribution struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean_ms"`
	P50   float64 `json:"p50_ms"`
	P95   float64 `json:"p95_ms"`
	P99   float64 `json:"p99_ms"`
	Max   float64 `json:"max_ms"`
}

// summarize usa o percentil por posto mais próximo.
func summarize(values []float64) Distribution {
	if len(values) == 0 {
		return Distribution{}
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	percentile := func(p float64) float64 {
		return sorted[max(0, int(math.Ceil(p*float64(len(sorted))/100))-1)]
	}
	return Distribution{len(sorted), sum / float64(len(sorted)), percentile(50), percentile(95), percentile(99), sorted[len(sorted)-1]}
}

// Result reúne as medidas de um cenário.
type Result struct {
	Scenario
	SendingSeconds    float64        `json:"sending_seconds"`
	ConnectMillis     int64          `json:"connect_ms"`
	Sent              int            `json:"sent"`
	Accepted          int            `json:"accepted"`
	Rejected          int            `json:"rejected"`
	Unanswered        int            `json:"unanswered"`
	Disconnects       int            `json:"disconnects"`
	SendErrors        int            `json:"send_errors"`
	Trades            int            `json:"trades"`
	SentPerSecond     float64        `json:"sent_per_second"`
	AcceptedPerSecond float64        `json:"accepted_per_second"`
	TradesPerSecond   float64        `json:"trades_per_second"`
	Response          Distribution   `json:"response"`
	TradeLatency      Distribution   `json:"trade"`
	Reasons           map[string]int `json:"reasons"`
	Usage             []Usage        `json:"usage"`
	Check             string         `json:"consistency"`
}

// result calcula as taxas sobre o intervalo do primeiro envio até a última
// resposta (ou negócio), para a fila que se formou também contar no tempo.
func (m *metrics) result(sc Scenario, start time.Time, sending time.Duration) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	per := func(n int, d time.Duration) float64 {
		if d <= 0 {
			return 0
		}
		return float64(n) / d.Seconds()
	}
	reasons := map[string]int{}
	for k, v := range m.reasons {
		reasons[k] = v
	}
	answered := max(sending, m.lastReply.Sub(start))
	traded := max(sending, m.lastTrade.Sub(start))
	return Result{
		Scenario: sc, SendingSeconds: sending.Seconds(), Sent: len(m.orders), Accepted: m.accepted, Rejected: m.rejected,
		Unanswered: len(m.orders) - m.accepted - m.rejected, Disconnects: m.disconnects, SendErrors: m.errs,
		Trades: len(m.trades), SentPerSecond: per(len(m.orders), sending),
		AcceptedPerSecond: per(m.accepted, answered), TradesPerSecond: per(len(m.trades), traded),
		Response: summarize(m.response), TradeLatency: summarize(m.trading), Reasons: reasons,
	}
}
