package db

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type recoveryBroadcast struct{}

func (recoveryBroadcast) Send([]byte) {}

// A new schema per test: no truncation/reset of the application's tables.
func recoveryDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("RECOVERY_TEST_DB_URL")
	if url == "" {
		t.Skip("RECOVERY_TEST_DB_URL não informado; integração PostgreSQL não executada")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("recovery_test_%d", time.Now().UnixNano())
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		admin.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(ctx, "DROP SCHEMA "+name+" CASCADE"); admin.Close(ctx) })
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET search_path TO "+name)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `CREATE TABLE users(id TEXT PRIMARY KEY,saldo BIGINT NOT NULL);
        CREATE TABLE inventory(user_id TEXT NOT NULL,ticker TEXT NOT NULL,quantity BIGINT NOT NULL,PRIMARY KEY(user_id,ticker));
        CREATE TABLE orders(id TEXT PRIMARY KEY,id_user TEXT NOT NULL,ticker TEXT NOT NULL,price BIGINT NOT NULL,quantity BIGINT NOT NULL,order_side SMALLINT NOT NULL,is_canceled BOOL NOT NULL,created_at TIMESTAMPTZ NOT NULL);
        CREATE TABLE trades(id BIGSERIAL PRIMARY KEY,trade_id TEXT UNIQUE,id_buy TEXT,id_sell TEXT,ticker TEXT,price BIGINT,quantity BIGINT,created_at TIMESTAMPTZ);
        CREATE TABLE trade_persistence_receipts(trade_id TEXT PRIMARY KEY,payload JSONB NOT NULL,persisted_at TIMESTAMPTZ NOT NULL DEFAULT now());
        INSERT INTO users VALUES('buyer',1000000),('seller',1000000);
        INSERT INTO inventory VALUES('buyer','TEST',0),('seller','TEST',100);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureDurableSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func recoveredMotor(t *testing.T, pool *pgxpool.Pool) (*user.UserManager, *engine.Exchange, *OrderStore, []engine.Trade) {
	t.Helper()
	um := &user.UserManager{Users: map[string]*user.User{}}
	store := NewOrderStore(pool, um)
	ex := engine.NewExchange(recoveryBroadcast{}, store)
	store.Bind(ex)
	store.SetAssets([]string{"TEST"})
	pending, err := Recover(context.Background(), pool, um, ex)
	if err != nil {
		t.Fatal(err)
	}
	return um, ex, store, pending
}
func recoveryOrder(id, owner string, side engine.OrderSide, price, qty int64) *engine.Order {
	return &engine.Order{Id: id, IdUser: owner, Ticker: "TEST", OrderSide: side, Price: price, Quantity: qty} }

func TestRecoveryOpenOrderReservesAndFIFO(t *testing.T) {
	pool := recoveryDatabase(t)
	_, _, store, _ := recoveredMotor(t, pool)
	if err := store.Submit(recoveryOrder("first", "buyer", engine.Buy, 50, 10)); err != nil {
		t.Fatal(err)
	}
	if err := store.Submit(recoveryOrder("second", "buyer", engine.Buy, 50, 10)); err != nil {
		t.Fatal(err)
	}
	um, ex, _, pending := recoveredMotor(t, pool)
	if len(pending) != 0 || um.Users["buyer"].SaldoCativo != 1000 || um.Users["buyer"].Saldo != 999000 {
		t.Fatal("reservas não restauradas")
	}
	if ex.Books["TEST"].BuyPQ.Top().Id != "first" {
		t.Fatal("FIFO perdido")
	}
}

func TestRecoveryPendingPartialAndCancel(t *testing.T) {
	for _, cancelRemaining := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_%v", cancelRemaining), func(t *testing.T) {
			pool := recoveryDatabase(t)
			_, _, store, _ := recoveredMotor(t, pool)
			buy := recoveryOrder("buy", "buyer", engine.Buy, 50, 10)
			if err := store.Submit(buy); err != nil {
				t.Fatal(err)
			}
			if err := store.Submit(recoveryOrder("sell", "seller", engine.Sell, 45, 4)); err != nil {
				t.Fatal(err)
			}
			if cancelRemaining {
				if _, err := store.Cancel(recoveryOrder("buy", "buyer", engine.Buy, 50, 6)); err != nil {
					t.Fatal(err)
				}
			}
			// Crash before financial commit: only the order journal exists.
			um, ex, _, pending := recoveredMotor(t, pool)
			if len(pending) != 1 {
				t.Fatalf("pending=%d", len(pending))
			}
			r := um.Reservas["buy"]
			open := int64(6)
			if cancelRemaining {
				open = 0
			}
			if r == nil || r.OpenQuantity != open || r.PendingQuantity != 4 {
				t.Fatalf("reserva inválida: %+v", r)
			}
			if open > 0 && ex.Books["TEST"].Orders["buy"].Quantity != open {
				t.Fatal("restante incorreto")
			}
			tr := pending[0]
			if err := um.LiquidarTrade(tr); err != nil {
				t.Fatal(err)
			}
			tx, err := pool.Begin(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if err := persistTrade(context.Background(), tx, tr); err != nil {
				tx.Rollback(context.Background())
				t.Fatal(err)
			}
			if err := tx.Commit(context.Background()); err != nil {
				t.Fatal(err)
			}
			// Second crash, after commit: no replay may move resources twice.
			um, _, _, pending = recoveredMotor(t, pool)
			if len(pending) != 0 {
				t.Fatal("execução confirmada ainda pendente")
			}
			u := um.Users["buyer"]
			if u.Saldo != 999800-open*50 || u.SaldoCativo != open*50 || u.Inventory["TEST"] != 4 {
				t.Fatalf("saldo/inventário divergente: %+v", u)
			}
			if err := um.LiquidarTrade(tr); err != nil {
				t.Fatalf("redelivery após restart: %v", err)
			}
			if u.Saldo != 999800-open*50 || u.Inventory["TEST"] != 4 {
				t.Fatal("replay duplicou recursos")
			}
			if err := um.LockerPreTrade(*recoveryOrder("sell", "seller", engine.Sell, 45, 1)); err == nil {
				t.Fatal("ID finalizado reutilizado após crash")
			}
		})
	}
}

func TestRecoveryJournalRollbackIsAtomic(t *testing.T) {
	pool := recoveryDatabase(t)
	_, _, store, _ := recoveredMotor(t, pool)
	if err := store.Submit(recoveryOrder("buy", "buyer", engine.Buy, 50, 10)); err != nil {
		t.Fatal(err)
	}
	tr := engine.Trade{IdTrade: "invalid", IdBuyOrder: "buy", IdSellOrder: "missing", IdBuy: "buyer", IdSell: "seller", Ticker: "TEST", PriceBuy: 50, PriceSell: 45, QuantitySell: 4, TradeAt: time.Now()}
	if err := store.RegistrarExecucao(tr); err == nil {
		t.Fatal("journal aceitou ordem inexistente")
	}
	var qty, count int64
	if err := pool.QueryRow(context.Background(), `SELECT quantity FROM orders WHERE id='buy'`).Scan(&qty); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM matching_outbox`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if qty != 10 || count != 0 {
		t.Fatalf("transação parcial: qty=%d outbox=%d", qty, count)
	}
}

func TestRejectedOrderReservesNothing(t *testing.T) {
	pool := recoveryDatabase(t)
	um, _, store, _ := recoveredMotor(t, pool)
	unknown := recoveryOrder("unknown", "buyer", engine.Buy, 50, 10)
	unknown.Ticker = "ZZZZ3"
	for _, o := range []*engine.Order{
		unknown,
		recoveryOrder("zero", "buyer", engine.Buy, 0, 10),
		recoveryOrder("huge", "buyer", engine.Buy, engine.MaxPrice+1, 1),
		recoveryOrder("broke", "buyer", engine.Buy, 1000000, 2),
		recoveryOrder("empty", "buyer", engine.Sell, 50, 1),
	} {
		if err := store.Submit(o); err == nil {
			t.Fatalf("ordem %s deveria ser recusada", o.Id)
		}
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM orders`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 || um.Users["buyer"].Saldo != 1000000 || um.Users["buyer"].SaldoCativo != 0 || len(um.Reservas) != 0 {
		t.Fatal("ordem recusada alterou o estado")
	}
}
