package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	rt "github.com/gabrielamb2k/Multiplayer-market-trading/internal/agents/randomtrader"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
)

// cancelLeftovers cancela as ordens que uma execução interrompida deixou
// abertas nas contas dos agentes e espera as execuções pendentes terminarem.
// Usa o mesmo caminho de um cliente comum: login e cancelamento pelo WebSocket.
func (r *runner) cancelLeftovers(ctx context.Context) error {
	rows, err := r.pool.Query(ctx, `SELECT id,id_user,ticker,price,quantity,order_side::int FROM orders
		WHERE id_user=ANY($1::text[]) AND quantity>0 AND is_canceled=FALSE`, r.ids)
	if err != nil {
		return err
	}
	orders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rt.Order, error) {
		o := rt.Order{Cancel: true}
		err := row.Scan(&o.ID, &o.User, &o.Ticker, &o.Price, &o.Quantity, &o.Side)
		return o, err
	})
	if err != nil {
		return err
	}
	if len(orders) > 0 {
		log.Printf("Cancelando %d ordens deixadas por uma execução anterior", len(orders))
		// Conexões temporárias: suas respostas não entram na nova execução.
		old := &runner{cfg: r.cfg, connections: map[string]*websocket.Conn{}, messages: make(chan incoming, 4096), done: make(chan struct{})}
		defer func() {
			close(old.done)
			for _, conn := range old.connections {
				conn.Close()
			}
		}()
		for _, o := range orders {
			if old.connections[o.User] == nil {
				if err := old.connect(ctx, o.User); err != nil {
					return err
				}
			}
			if err := old.send(o); err != nil {
				return err
			}
		}
	}
	// As conexões temporárias ficam abertas até o banco confirmar tudo.
	return r.waitIdle(ctx)
}

func (r *runner) waitIdle(ctx context.Context) error {
	for {
		var busy int
		if err := r.pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM orders WHERE id_user=ANY($1::text[]) AND quantity>0 AND is_canceled=FALSE) +
			(SELECT count(*) FROM matching_outbox WHERE settled=FALSE AND (payload->>'id_buy'=ANY($1::text[]) OR payload->>'id_sell'=ANY($1::text[])))`,
			r.ids).Scan(&busy); err != nil {
			return fmt.Errorf("conferir pendências: %w", err)
		}
		if busy == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("ordens ou execuções anteriores continuam pendentes")
		case <-time.After(300 * time.Millisecond):
		}
	}
}
