package marketview

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeTrades struct{ err error }

func (s fakeTrades) Recent(ctx context.Context, ticker string, limit int) ([]Trade, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []Trade{{ID: "real-id", Ticker: ticker, Price: 10000, Quantity: 3, At: time.Now().UTC(), PersistedAt: time.Now().UTC()}}, nil
}
func TestReadOnlyMarketEndpoints(t *testing.T) {
	mux := http.NewServeMux()
	RegisterSource(mux, engine.NewExchange(nil, nil), fakeTrades{})
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/market/book?ticker=PETR4", 200},
		{"GET", "/market/trades?ticker=PETR4&limit=1", 200},
		{"POST", "/market/book?ticker=PETR4", 405},
		{"GET", "/market/trades", 400},
		{"GET", "/market/book?ticker=PETR4&limit=51", 400},
		{"GET", "/market/trades?ticker=PETR4&limit=2001", 400},
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != tc.code {
			t.Fatalf("%s: %d", tc.path, rr.Code)
		}
		if tc.code == 200 {
			var data map[string]any
			if err := json.Unmarshal(rr.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if rr.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("stale HTTP caching enabled")
			}
			if data["ticker"] != "PETR4" {
				t.Fatal(data)
			}
		}
	}
}
func TestDBFailureIsNotAnEmptyHistory(t *testing.T) {
	mux := http.NewServeMux()
	RegisterSource(mux, engine.NewExchange(nil, nil), fakeTrades{errors.New("DB down")})
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/market/trades?ticker=PETR4", nil))
	if rr.Code != 503 {
		t.Fatal(rr.Code)
	}
}
