package db

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/observability"
	"math"
	"sort"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed durable_schema.sql
var durableSchema string

func EnsureDurableSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, durableSchema)
	return err
}

// Run before the consumer and HTTP server. No AddOrder/Match during restore:
// every reservation must exist before any execution can be registered.
func Recover(ctx context.Context, pool *pgxpool.Pool, um *user.UserManager, ex *engine.Exchange) ([]engine.Trade, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	rows, err := tx.Query(ctx, `SELECT id,saldo FROM users`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var cash int64
		if err := rows.Scan(&id, &cash); err != nil {
			rows.Close()
			return nil, err
		}
		um.Users[id] = &user.User{Id: id, Saldo: cash, Inventory: map[string]int64{}, InventoryCativo: map[string]int64{}}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT user_id,ticker,quantity FROM inventory`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, ticker string
		var qty int64
		if err := rows.Scan(&id, &ticker, &qty); err != nil {
			rows.Close()
			return nil, err
		}
		u := um.Users[id]
		if u == nil {
			rows.Close()
			return nil, fmt.Errorf("inventário sem conta %s", id)
		}
		u.Inventory[ticker] = qty
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	all := map[string]*engine.Order{}
	var ordered []*engine.Order
	rows, err = tx.Query(ctx, `SELECT id,id_user,ticker,price,quantity,order_side,is_canceled,created_at,order_sequence
        FROM orders ORDER BY order_sequence,id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		o := new(engine.Order)
		var side int16
		if err := rows.Scan(&o.Id, &o.IdUser, &o.Ticker, &o.Price, &o.Quantity, &side, &o.IsCanceled, &o.CreateAt, &o.In); err != nil {
			rows.Close()
			return nil, err
		}
		o.OrderSide = engine.OrderSide(side)
		all[o.Id] = o
		ordered = append(ordered, o)
		if o.IsCanceled && o.Quantity != 0 {
			rows.Close()
			return nil, fmt.Errorf("ordem cancelada legada com quantidade: %s; reconciliar antes do recovery", o.Id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	pendingQty := map[string]int64{}
	var pending []engine.Trade
	rows, err = tx.Query(ctx, `SELECT payload FROM matching_outbox WHERE settled=FALSE ORDER BY sequence`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var payload []byte
		var t engine.Trade
		if err := rows.Scan(&payload); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(payload, &t); err != nil {
			rows.Close()
			return nil, err
		}
		if t.QuantitySell <= 0 || t.IdBuyOrder == t.IdSellOrder {
			rows.Close()
			return nil, fmt.Errorf("journal inválido: %s", t.IdTrade)
		}
		for _, id := range []string{t.IdBuyOrder, t.IdSellOrder} {
			if all[id] == nil || pendingQty[id] > math.MaxInt64-t.QuantitySell {
				rows.Close()
				return nil, fmt.Errorf("ordem ausente/overflow no journal: %s", id)
			}
			pendingQty[id] += t.QuantitySell
		}
		pending = append(pending, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, o := range ordered {
		// PostgreSQL balances already include settled trades. Reserve ONLY
		// remaining open quantities plus executions not yet committed.
		p := pendingQty[o.Id]
		if o.Quantity > math.MaxInt64-p {
			return nil, fmt.Errorf("overflow de quantidade: %s", o.Id)
		}
		copy := *o
		copy.Quantity += p
		if copy.Quantity > 0 {
			if err := um.LockerPreTrade(copy); err != nil {
				return nil, fmt.Errorf("restaurar reserva %s: %w", o.Id, err)
			}
		}
	}
	for _, t := range pending {
		if err := um.RegistrarExecucao(t); err != nil {
			return nil, fmt.Errorf("restaurar execução %s: %w", t.IdTrade, err)
		}
	}
	// Completed identities make old, already committed AMQP deliveries safe
	// even after their reservations have been removed.
	rows, err = tx.Query(ctx, `SELECT payload FROM trade_persistence_receipts ORDER BY persisted_at,trade_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var payload []byte
		var t engine.Trade
		if err := rows.Scan(&payload); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal(payload, &t); err != nil {
			rows.Close()
			return nil, err
		}
		if err := um.RestoreSettledExecution(t); err != nil {
			rows.Close()
			return nil, err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, o := range ordered {
		um.RememberOrderID(o.Id)
		if o.Quantity > 0 && !o.IsCanceled {
			if err := ex.RestoreOrder(o); err != nil {
				return nil, err
			}
			observability.Order("restored", o)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return pending, nil
}

// New orders committed immediately before a crash may not have entered the
// book yet. Resume deterministic matching only after AMQP is ready.
func ResumeMatching(ex *engine.Exchange) error {
	tickers := make([]string, 0, len(ex.Books))
	for ticker := range ex.Books {
		tickers = append(tickers, ticker)
	}
	sort.Strings(tickers)
	for _, ticker := range tickers {
		if err := ex.Books[ticker].ResumeMatching(); err != nil {
			return err
		}
	}
	return nil
}
