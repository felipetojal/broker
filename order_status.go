package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// orderStatus informa o que o banco sabe sobre uma ordem. Quantidade restante
// zero sem cancelamento significa ordem totalmente executada.
type orderStatus struct {
	ID         string `json:"id"`
	Registered bool   `json:"registered"`
	Remaining  int64  `json:"remaining"`
	Filled     int64  `json:"filled"`
	Canceled   bool   `json:"canceled"`
	Status     string `json:"status"`
}

// registerOrderStatus publica GET /orders/status?id=, usado depois de uma queda
// para descobrir o destino de ordens enviadas sem resposta. Cada investidor só
// enxerga as próprias ordens.
func registerOrderStatus(mux *http.ServeMux, service *auth.Service, pool *pgxpool.Pool) {
	mux.HandleFunc("/orders/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Método não permitido", http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		session, err := service.Authenticate(ctx, token)
		if errors.Is(err, auth.ErrInvalidToken) {
			http.Error(w, "Não autorizado", http.StatusUnauthorized)
			return
		}
		status := orderStatus{ID: r.URL.Query().Get("id")}
		if err == nil {
			err = pool.QueryRow(ctx,
				`SELECT quantity, filled_quantity, is_canceled FROM orders WHERE id=$1 AND id_user=$2`,
				status.ID, session.UserID,
			).Scan(&status.Remaining, &status.Filled, &status.Canceled)
			status.Registered = err == nil
			if errors.Is(err, pgx.ErrNoRows) {
				err = nil
			}
		}
		if err != nil {
			log.Printf("consulta de ordem: %v", err)
			http.Error(w, "Consulta indisponível", http.StatusServiceUnavailable)
			return
		}
		status.Status = deriveOrderStatus(status.Registered, status.Canceled, status.Remaining, status.Filled)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(status)
	})
}
func deriveOrderStatus(registered, canceled bool, remaining, filled int64) string {
	if !registered {
		return "not_found"
	}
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