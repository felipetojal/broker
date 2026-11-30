package market

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Quote é a situação atual de um ativo. Campos ausentes viram null: um ativo
// pode ainda não ter negócios ou ofertas.
type Quote struct {
	Asset
	LastPrice *int64   `json:"last_price"`
	Change    *int64   `json:"change"`
	ChangePct *float64 `json:"change_pct"`
	Volume    int64    `json:"volume"`
	Trades    int64    `json:"trades"`
	Bid       *int64   `json:"bid"`
	Ask       *int64   `json:"ask"`
}

func quote(a Asset, s tradeStats, m engine.Metricas) Quote {
	q := Quote{Asset: a, Volume: s.Volume, Trades: s.Trades}
	if s.Trades > 0 {
		last, change := s.LastPrice, s.LastPrice-a.ReferencePrice
		pct := float64(change) * 100 / float64(a.ReferencePrice)
		q.LastPrice, q.Change, q.ChangePct = &last, &change, &pct
	}
	if m.HasBid {
		q.Bid = &m.Bid
	}
	if m.HasAsk {
		q.Ask = &m.Ask
	}
	return q
}

// Register publica GET /market/assets. As estatísticas do banco são
// compartilhadas por um segundo entre os clientes.
func Register(mux *http.ServeMux, ex *engine.Exchange, pool *pgxpool.Pool, assets []Asset) {
	var mu sync.Mutex
	var cached map[string]tradeStats
	var cachedAt time.Time
	stats := func(ctx context.Context) (map[string]tradeStats, error) {
		mu.Lock()
		defer mu.Unlock()
		if cached != nil && time.Since(cachedAt) < time.Second {
			return cached, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		fresh, err := loadStats(ctx, pool)
		if err != nil {
			return nil, err
		}
		cached, cachedAt = fresh, time.Now()
		return cached, nil
	}
	mux.HandleFunc("/market/assets", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
			return
		}
		current, err := stats(r.Context())
		if err != nil {
			log.Printf("ativos: %v", err)
			http.Error(w, "Dados de mercado indisponíveis", http.StatusServiceUnavailable)
			return
		}
		quotes := make([]Quote, 0, len(assets))
		for _, a := range assets {
			var m engine.Metricas
			if book, ok := ex.GetBook(a.Ticker); ok {
				m, _ = book.GetMetricas()
			}
			quotes = append(quotes, quote(a, current[a.Ticker], m))
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(struct {
			Assets []Quote `json:"assets"`
		}{quotes})
	})
}
