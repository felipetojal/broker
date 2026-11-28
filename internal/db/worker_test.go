package db

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Embutir pgx.Tx permite simular somente os métodos usados por persistTrade.
type receiptTx struct {
	pgx.Tx
	duplicate bool
	same      bool
	failAt    int
	calls     int
}

func (tx *receiptTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	tx.calls++
	if tx.calls == tx.failAt {
		return pgconn.CommandTag{}, errors.New("falha simulada")
	}
	if tx.calls == 1 && tx.duplicate {
		return pgconn.NewCommandTag("INSERT 0 0"), nil
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type boolRow bool

func (row boolRow) Scan(dest ...any) error {
	*(dest[0].(*bool)) = bool(row)
	return nil
}

func (tx *receiptTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return boolRow(tx.same)
}

func validTrade() engine.Trade {
	return engine.Trade{IdTrade: "trade-1", IdBuyOrder: "buy-1", IdSellOrder: "sell-1",
		IdBuy: "buyer", IdSell: "seller", Ticker: "TEST", PriceSell: 90,
		PriceBuy: 100, QuantitySell: 4, TradeAt: time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)}
}

func TestPersistTradeNew(t *testing.T) {
	tx := &receiptTx{}
	if err := persistTrade(context.Background(), tx, validTrade()); err != nil {
		t.Fatal(err)
	}
	// Recibo, histórico, débito, crédito, retirada, entrega e outbox.
	if tx.calls != 7 {
		t.Fatalf("esperava 7 comandos; recebeu %d", tx.calls)
	}
}

func TestPersistTradeDuplicateDoesNotMoveResources(t *testing.T) {
	tx := &receiptTx{duplicate: true, same: true}
	if err := persistTrade(context.Background(), tx, validTrade()); err != nil {
		t.Fatal(err)
	}
	if tx.calls != 1 {
		t.Fatalf("duplicata executou movimentações: %d comandos", tx.calls)
	}
}

func TestPersistTradeConflictingID(t *testing.T) {
	tx := &receiptTx{duplicate: true, same: false}
	if err := persistTrade(context.Background(), tx, validTrade()); err == nil {
		t.Fatal("conflito aceito")
	}
	if tx.calls != 1 {
		t.Fatal("conflito movimentou recursos")
	}
}

func TestPersistTradeStopsOnDatabaseError(t *testing.T) {
	tx := &receiptTx{failAt: 3}
	if err := persistTrade(context.Background(), tx, validTrade()); err == nil {
		t.Fatal("falha ignorada")
	}
	if tx.calls != 3 {
		t.Fatal("continuou após falha")
	}
}

func TestPersistTradeRejectsOverflowBeforeSQL(t *testing.T) {
	tx := &receiptTx{}
	trade := validTrade()
	trade.QuantitySell = math.MaxInt64
	if err := persistTrade(context.Background(), tx, trade); err == nil {
		t.Fatal("overflow aceito")
	}
	if tx.calls != 0 {
		t.Fatal("trade inválido chegou ao banco")
	}
}
