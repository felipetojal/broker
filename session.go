package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/ws"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newAuthService lê do ambiente a chave dos tokens, a duração das sessões e o
// capital entregue a cada novo investidor.
func newAuthService(pool *pgxpool.Pool, um *user.UserManager, tickers []string) (*auth.Service, error) {
	ttl, err := time.ParseDuration(envOr("SESSION_TTL", "8h"))
	if err != nil {
		return nil, fmt.Errorf("SESSION_TTL inválido: %w", err)
	}
	cash, err := strconv.ParseInt(envOr("INITIAL_CASH", "1000000"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("INITIAL_CASH inválido: %w", err)
	}
	stock, err := strconv.ParseInt(envOr("INITIAL_STOCK", "100"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("INITIAL_STOCK inválido: %w", err)
	}
	return auth.NewService(pool, um, auth.Config{
		Secret: []byte(os.Getenv("JWT_SECRET")), SessionTTL: ttl,
		Tickers: tickers, InitialCash: cash, InitialStock: stock,
	})
}

// webSocketSession liga uma sessão autenticada à conexão em tempo real.
func webSocketSession(service *auth.Service, s auth.Session) ws.Session {
	return ws.Session{
		UserID:    s.UserID,
		ID:        s.ID,
		ExpiresAt: s.ExpiresAt,
		StillActive: func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			active, err := service.Active(ctx, s)
			return err == nil && active
		},
		Greeting: func() ([]byte, error) {
			state, err := service.State(s)
			if err != nil {
				return nil, err
			}
			return json.Marshal(state)
		},
	}
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
