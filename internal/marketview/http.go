// Package marketview exposes public, read-only market data for the dashboard.
package marketview

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Trade struct {
	ID          string    `json:"id_trade"`
	Ticker      string    `json:"ticker"`
	Price       int64     `json:"price"`
	Quantity    int64     `json:"quantity"`
	At          time.Time `json:"trade_at"`
	PersistedAt time.Time `json:"persisted_at"`
}

type TradeSource interface {
	Recent(context.Context, string, int) ([]Trade, error)
}
type postgresTrades struct{ pool *pgxpool.Pool }

func (p postgresTrades) Recent(ctx context.Context, ticker string, limit int) ([]Trade, error) {
	// Financial receipts exist only after the financial transaction has committed.
	// No current RAM matches or unsettled outbox payloads are exposed as trades.
	rows, err := p.pool.Query(ctx, `SELECT trade_id,
  (payload->>'price')::bigint,(payload->>'quantity')::bigint,
  (payload->>'TradeAt')::timestamptz,persisted_at
  FROM trade_persistence_receipts WHERE payload->>'ticker'=$1
  ORDER BY persisted_at DESC,trade_id DESC LIMIT $2`, ticker, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Trade{}
	for rows.Next() {
		var t Trade
		t.Ticker = ticker
		if err := rows.Scan(&t.ID, &t.Price, &t.Quantity, &t.At, &t.PersistedAt); err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}

// Register adds only new API routes; existing /market/metrics, /ws and /dashboard
// handlers remain untouched. Call once before ListenAndServe.
func Register(mux *http.ServeMux, ex *engine.Exchange, pool *pgxpool.Pool) {
	RegisterSource(mux, ex, postgresTrades{pool})
}

// RegisterSource also permits deterministic HTTP contract tests without a DB.
func RegisterSource(mux *http.ServeMux, ex *engine.Exchange, source TradeSource) {
	mux.HandleFunc("/market/book", func(w http.ResponseWriter, r *http.Request) {
		ticker, limit, ok := query(w, r, 20, 50)
		if !ok {
			return
		}
		s, err := ex.DashboardSnapshot(ticker, limit)
		if err != nil {
			http.Error(w, "Não foi possível obter o livro", http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, s)
	})
	mux.HandleFunc("/market/trades", func(w http.ResponseWriter, r *http.Request) {
		ticker, limit, ok := query(w, r, 1000, 2000)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		trades, err := source.Recent(ctx, ticker, limit)
		if err != nil {
			http.Error(w, "Histórico indisponível; confira PostgreSQL e recibos financeiros", http.StatusServiceUnavailable)
			return
		}
		if trades == nil {
			trades = []Trade{}
		}
		writeJSON(w, struct {
			Ticker     string    `json:"ticker"`
			ObservedAt time.Time `json:"observed_at"`
			Limit      int       `json:"limit"`
			AtCapacity bool      `json:"at_capacity"`
			Trades     []Trade   `json:"trades"`
		}{ticker, time.Now().UTC(), limit, len(trades) == limit, trades})
	})
}

var symbol = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

func query(w http.ResponseWriter, r *http.Request, defaultLimit, max int) (string, int, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
		return "", 0, false
	}
	ticker := strings.TrimSpace(r.URL.Query().Get("ticker"))
	if !symbol.MatchString(ticker) {
		http.Error(w, "Informe um ticker válido", http.StatusBadRequest)
		return "", 0, false
	}
	limit := defaultLimit
	if value := r.URL.Query().Get("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > max {
			http.Error(w, "Limite inválido", http.StatusBadRequest)
			return "", 0, false
		}
		limit = n
	}
	return ticker, limit, true
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}


func RegisterExport(mux *http.ServeMux, ex *engine.Exchange) {
	mux.HandleFunc("/test/export", func(w http.ResponseWriter, r *http.Request) {
		ticker, _, ok := query(w, r, 1, 1)
		if !ok {
			return
		}

		book, exists := ex.GetBook(ticker)
		if !exists {
			http.Error(w, "Livro não encontrado", http.StatusNotFound)
			return
		}

		writeJSON(w, struct {
			Ticker string            `json:"ticker"`
			engine.BookExport
		}{
			Ticker:     ticker,
			BookExport: book.ExportData(),
		})
	})
}
