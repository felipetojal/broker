package homebroker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
)

type fakeAuth map[string]auth.Session

func (f fakeAuth) Authenticate(_ context.Context, token string) (auth.Session, error) {
	s, ok := f[token]
	if !ok {
		return auth.Session{}, auth.ErrInvalidToken
	}
	return s, nil
}

type fakeSource struct {
	snapshots       map[string]user.Snapshot
	portfolioTrades map[string][]TradeRecord
	marketPrices    map[string]int64
	referencePrices map[string]int64
	orders          map[string][]OrderHistoryItem
	trades          map[string][]TradeHistoryItem
}

func (f *fakeSource) Snapshot(userID string) (user.Snapshot, error) {
	s, ok := f.snapshots[userID]
	if !ok {
		return user.Snapshot{}, user.ErrUserNotFound
	}
	return s, nil
}

func (f *fakeSource) PortfolioTrades(_ context.Context, userID string) ([]TradeRecord, error) {
	return f.portfolioTrades[userID], nil
}

func (f *fakeSource) MarketPrices(_ context.Context) (map[string]int64, map[string]int64, error) {
	return f.marketPrices, f.referencePrices, nil
}

func (f *fakeSource) OrderHistory(_ context.Context, userID string, limit int) ([]OrderHistoryItem, error) {
	list := f.orders[userID]
	if len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}

func (f *fakeSource) TradeHistory(_ context.Context, userID string, limit int) ([]TradeHistoryItem, error) {
	list := f.trades[userID]
	if len(list) > limit {
		return list[:limit], nil
	}
	return list, nil
}

func newTestMux() *http.ServeMux {
	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	authenticator := fakeAuth{
		"tok-alice": {ID: "s1", UserID: "alice"},
		"tok-bob":   {ID: "s2", UserID: "bob"},
	}
	source := &fakeSource{
		snapshots: map[string]user.Snapshot{
			"alice": {
				UserID: "alice", Cash: 80_000, ReservedCash: 10_000,
				Positions: map[string]user.Position{"PETR4": {Available: 10, Reserved: 0}},
			},
			"bob": {
				UserID: "bob", Cash: 200_000, ReservedCash: 0,
				Positions: map[string]user.Position{"VALE3": {Available: 50, Reserved: 0}},
			},
		},
		portfolioTrades: map[string][]TradeRecord{
			"alice": {{Ticker: "PETR4", IsBuy: true, Quantity: 10, Price: 1000}},
			"bob":   {{Ticker: "VALE3", IsBuy: true, Quantity: 50, Price: 2000}},
		},
		marketPrices:    map[string]int64{"PETR4": 1200, "VALE3": 1900},
		referencePrices: map[string]int64{"PETR4": 1000, "VALE3": 2000},
		orders: map[string][]OrderHistoryItem{
			"alice": {{ID: "ord-alice", Ticker: "PETR4", Side: 1, Price: 1000, Remaining: 0, Filled: 10, Status: "filled", CreatedAt: now}},
			"bob":   {{ID: "ord-bob", Ticker: "VALE3", Side: 1, Price: 2000, Remaining: 0, Filled: 50, Status: "filled", CreatedAt: now}},
		},
		trades: map[string][]TradeHistoryItem{
			"alice": {{ID: "tr-alice", Ticker: "PETR4", Side: "buy", Price: 1000, Quantity: 10, Total: 10_000, CreatedAt: now}},
			"bob":   {{ID: "tr-bob", Ticker: "VALE3", Side: "buy", Price: 2000, Quantity: 50, Total: 100_000, CreatedAt: now}},
		},
	}

	mux := http.NewServeMux()
	RegisterWithDeps(mux, authenticator, source)
	return mux
}

func TestHomeBroker_RequiresAuthAndGET(t *testing.T) {
	mux := newTestMux()

	for _, path := range []string{"/portfolio", "/orders/history", "/trades/history"} {
		// Sem token -> 401
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s sem token: status=%d, esperado 401", path, rec.Code)
		}

		// Método POST -> 405
		req = httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer tok-alice")
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: status=%d, esperado 405", path, rec.Code)
		}
	}
}

func TestHomeBroker_UserIsolation(t *testing.T) {
	mux := newTestMux()

	// 1. /portfolio de Alice não pode expor dados de Bob
	req := httptest.NewRequest(http.MethodGet, "/portfolio", nil)
	req.Header.Set("Authorization", "Bearer tok-alice")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /portfolio status=%d, esperado 200", rec.Code)
	}
	var portfolio struct {
		UserID string `json:"user_id"`
		PortfolioSummary
	}
	if err := json.NewDecoder(rec.Body).Decode(&portfolio); err != nil {
		t.Fatal(err)
	}
	if portfolio.UserID != "alice" || len(portfolio.Positions) != 1 || portfolio.Positions[0].Ticker != "PETR4" {
		t.Fatalf("portfolio vazou ou divergiu: %+v", portfolio)
	}
	if portfolio.TotalEquity != 102_000 || portfolio.UnrealizedPnL != 2000 {
		t.Fatalf("cálculo inesperado: equity=%d unrealized=%d", portfolio.TotalEquity, portfolio.UnrealizedPnL)
	}

	// 2. /orders/history de Bob retorna apenas ordens de Bob
	req = httptest.NewRequest(http.MethodGet, "/orders/history", nil)
	req.Header.Set("Authorization", "Bearer tok-bob")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /orders/history status=%d, esperado 200", rec.Code)
	}
	var ordersResp struct {
		Orders []OrderHistoryItem `json:"orders"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&ordersResp); err != nil {
		t.Fatal(err)
	}
	if len(ordersResp.Orders) != 1 || ordersResp.Orders[0].ID != "ord-bob" {
		t.Fatalf("histórico de ordens de bob inesperado: %+v", ordersResp.Orders)
	}

	// 3. /trades/history de Alice retorna apenas trades de Alice
	req = httptest.NewRequest(http.MethodGet, "/trades/history", nil)
	req.Header.Set("Authorization", "Bearer tok-alice")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /trades/history status=%d, esperado 200", rec.Code)
	}
	var tradesResp struct {
		Trades []TradeHistoryItem `json:"trades"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&tradesResp); err != nil {
		t.Fatal(err)
	}
	if len(tradesResp.Trades) != 1 || tradesResp.Trades[0].ID != "tr-alice" {
		t.Fatalf("histórico de trades de alice inesperado: %+v", tradesResp.Trades)
	}
}

func TestHomeBroker_InvalidLimit(t *testing.T) {
	mux := newTestMux()
	for _, path := range []string{"/orders/history?limit=0", "/trades/history?limit=999", "/orders/history?limit=abc"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer tok-alice")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s: status=%d, esperado 400", path, rec.Code)
		}
	}
}