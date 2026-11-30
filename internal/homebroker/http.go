package homebroker

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/market"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultHistoryLimit = 50
	maxHistoryLimit     = 200
)

type Authenticator interface {
	Authenticate(ctx context.Context, token string) (auth.Session, error)
}

type OrderHistoryItem struct {
	ID        string    `json:"id"`
	Ticker    string    `json:"ticker"`
	Side      int16     `json:"type"`
	Price     int64     `json:"price"`
	Remaining int64     `json:"remaining"`
	Filled    int64     `json:"filled"`
	Canceled  bool      `json:"canceled"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type TradeHistoryItem struct {
	ID        string    `json:"id"`
	Ticker    string    `json:"ticker"`
	Side      string    `json:"side"`
	Price     int64     `json:"price"`
	Quantity  int64     `json:"quantity"`
	Total     int64     `json:"total"`
	CreatedAt time.Time `json:"created_at"`
}

type DataSource interface {
	Snapshot(userID string) (user.Snapshot, error)
	PortfolioTrades(ctx context.Context, userID string) ([]TradeRecord, error)
	MarketPrices(ctx context.Context) (marketPrices map[string]int64, referencePrices map[string]int64, err error)
	OrderHistory(ctx context.Context, userID string, limit int) ([]OrderHistoryItem, error)
	TradeHistory(ctx context.Context, userID string, limit int) ([]TradeHistoryItem, error)
}

type postgresSource struct {
	pool            *pgxpool.Pool
	um              *user.UserManager
	referencePrices map[string]int64
}

func (s *postgresSource) Snapshot(userID string) (user.Snapshot, error) {
	return s.um.Snapshot(userID)
}

func (s *postgresSource) PortfolioTrades(ctx context.Context, userID string) ([]TradeRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT ticker, id_buy, id_sell, price, quantity
		FROM trades
		WHERE id_buy = $1 OR id_sell = $1
		ORDER BY id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TradeRecord
	for rows.Next() {
		var ticker, idBuy, idSell string
		var price, qty int64
		if err := rows.Scan(&ticker, &idBuy, &idSell, &price, &qty); err != nil {
			return nil, err
		}
		if idBuy == userID {
			out = append(out, TradeRecord{Ticker: ticker, IsBuy: true, Quantity: qty, Price: price})
		}
		if idSell == userID {
			out = append(out, TradeRecord{Ticker: ticker, IsBuy: false, Quantity: qty, Price: price})
		}
	}
	return out, rows.Err()
}

func (s *postgresSource) MarketPrices(ctx context.Context) (map[string]int64, map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (ticker) ticker, price
		FROM trades
		ORDER BY ticker, id DESC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	prices := make(map[string]int64)
	for rows.Next() {
		var ticker string
		var price int64
		if err := rows.Scan(&ticker, &price); err != nil {
			return nil, nil, err
		}
		prices[ticker] = price
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return prices, s.referencePrices, nil
}

func (s *postgresSource) OrderHistory(ctx context.Context, userID string, limit int) ([]OrderHistoryItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, ticker, order_side, price, quantity, filled_quantity, is_canceled, created_at
		FROM orders
		WHERE id_user = $1
		ORDER BY order_sequence DESC, created_at DESC, id DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []OrderHistoryItem{}
	for rows.Next() {
		var item OrderHistoryItem
		if err := rows.Scan(
			&item.ID, &item.Ticker, &item.Side, &item.Price,
			&item.Remaining, &item.Filled, &item.Canceled, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.Status = deriveOrderStatus(item.Canceled, item.Remaining, item.Filled)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *postgresSource) TradeHistory(ctx context.Context, userID string, limit int) ([]TradeHistoryItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(trade_id, id::text), ticker, id_buy, id_sell, price, quantity, created_at
		FROM trades
		WHERE id_buy = $1 OR id_sell = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []TradeHistoryItem{}
	for rows.Next() {
		var id, ticker, idBuy, idSell string
		var price, qty int64
		var createdAt time.Time
		if err := rows.Scan(&id, &ticker, &idBuy, &idSell, &price, &qty, &createdAt); err != nil {
			return nil, err
		}
		side := "sell"
		if idBuy == userID && idSell == userID {
			side = "self"
		} else if idBuy == userID {
			side = "buy"
		}
		items = append(items, TradeHistoryItem{
			ID:        id,
			Ticker:    ticker,
			Side:      side,
			Price:     price,
			Quantity:  qty,
			Total:     price * qty,
			CreatedAt: createdAt,
		})
	}
	return items, rows.Err()
}

func Register(
	mux *http.ServeMux,
	service *auth.Service,
	pool *pgxpool.Pool,
	um *user.UserManager,
	assets []market.Asset,
) {
	refs := make(map[string]int64, len(assets))
	for _, a := range assets {
		refs[a.Ticker] = a.ReferencePrice
	}
	RegisterWithDeps(mux, service, &postgresSource{
		pool:            pool,
		um:              um,
		referencePrices: refs,
	})
}

// permite testes unitários de contrato e isolamento sem PostgreSQL.
func RegisterWithDeps(mux *http.ServeMux, authenticator Authenticator, source DataSource) {
	mux.HandleFunc("/portfolio", func(w http.ResponseWriter, r *http.Request) {
		session, ctx, cancel, ok := authenticateGET(w, r, authenticator)
		if !ok {
			return
		}
		defer cancel()

		snap, err := source.Snapshot(session.UserID)
		if errors.Is(err, user.ErrUserNotFound) {
			http.Error(w, "Conta não encontrada", http.StatusNotFound)
			return
		}
		if err != nil {
			log.Printf("portfolio snapshot: %v", err)
			http.Error(w, "Carteira indisponível", http.StatusServiceUnavailable)
			return
		}

		trades, err := source.PortfolioTrades(ctx, session.UserID)
		if err != nil {
			log.Printf("portfolio trades: %v", err)
			http.Error(w, "Carteira indisponível", http.StatusServiceUnavailable)
			return
		}
		marketPrices, referencePrices, err := source.MarketPrices(ctx)
		if err != nil {
			log.Printf("portfolio preços: %v", err)
			http.Error(w, "Carteira indisponível", http.StatusServiceUnavailable)
			return
		}

		holdings := make(map[string]Holding, len(snap.Positions))
		for ticker, pos := range snap.Positions {
			holdings[ticker] = Holding{Available: pos.Available, Reserved: pos.Reserved}
		}

		summary := CalculatePortfolio(
			snap.Cash,
			snap.ReservedCash,
			holdings,
			trades,
			marketPrices,
			referencePrices,
		)
		writeJSON(w, struct {
			UserID string `json:"user_id"`
			PortfolioSummary
		}{
			UserID:           session.UserID,
			PortfolioSummary: summary,
		})
	})

	mux.HandleFunc("/orders/history", func(w http.ResponseWriter, r *http.Request) {
		session, ctx, cancel, ok := authenticateGET(w, r, authenticator)
		if !ok {
			return
		}
		defer cancel()

		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}
		orders, err := source.OrderHistory(ctx, session.UserID, limit)
		if err != nil {
			log.Printf("histórico de ordens: %v", err)
			http.Error(w, "Histórico indisponível", http.StatusServiceUnavailable)
			return
		}
		if orders == nil {
			orders = []OrderHistoryItem{}
		}
		writeJSON(w, struct {
			Orders []OrderHistoryItem `json:"orders"`
		}{Orders: orders})
	})

	mux.HandleFunc("/trades/history", func(w http.ResponseWriter, r *http.Request) {
		session, ctx, cancel, ok := authenticateGET(w, r, authenticator)
		if !ok {
			return
		}
		defer cancel()

		limit, ok := parseLimit(w, r)
		if !ok {
			return
		}
		trades, err := source.TradeHistory(ctx, session.UserID, limit)
		if err != nil {
			log.Printf("histórico de negociações: %v", err)
			http.Error(w, "Histórico indisponível", http.StatusServiceUnavailable)
			return
		}
		if trades == nil {
			trades = []TradeHistoryItem{}
		}
		writeJSON(w, struct {
			Trades []TradeHistoryItem `json:"trades"`
		}{Trades: trades})
	})
}

func authenticateGET(
	w http.ResponseWriter,
	r *http.Request,
	authenticator Authenticator,
) (auth.Session, context.Context, context.CancelFunc, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
		return auth.Session{}, nil, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	session, err := authenticator.Authenticate(ctx, token)
	if errors.Is(err, auth.ErrInvalidToken) {
		cancel()
		http.Error(w, "Não autorizado", http.StatusUnauthorized)
		return auth.Session{}, nil, nil, false
	}
	if err != nil {
		cancel()
		log.Printf("homebroker auth: %v", err)
		http.Error(w, "Serviço indisponível", http.StatusServiceUnavailable)
		return auth.Session{}, nil, nil, false
	}
	return session, ctx, cancel, true
}

func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return defaultHistoryLimit, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxHistoryLimit {
		http.Error(w, "Limite inválido", http.StatusBadRequest)
		return 0, false
	}
	return n, true
}

func deriveOrderStatus(canceled bool, remaining, filled int64) string {
	if canceled {
		return "canceled"
	}
	if remaining == 0 {
		return "filled"
	}
	if filled > 0 {
		return "partial"
	}
	return "open"
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}