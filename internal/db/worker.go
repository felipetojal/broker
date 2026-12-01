package db

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/observability"
	"math"
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/engine"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Result deve ser um canal com buffer suficiente para todas as tarefas em voo.
// O worker envia exatamente uma resposta por solicitação e não fecha Result.
type PersistRequest struct {
	Trade  engine.Trade
	Result chan<- PersistResult
}

type PersistResult struct {
	TradeID string
	Err     error
}

type BatchWorker struct {
	pool      *pgxpool.Pool
	batch     []PersistRequest
	batchSize int
}

func NewBatchWorker(pool *pgxpool.Pool, size int) *BatchWorker {
	if pool == nil || size <= 0 {
		panic("BatchWorker exige pool e tamanho positivo")
	}
	return &BatchWorker{pool: pool, batch: make([]PersistRequest, 0, size), batchSize: size}
}

// Execute apenas uma instância deste método por worker.
// Falhas de lote chegam pelo Result; o retorno representa o encerramento.
func (bw *BatchWorker) StartBatchProcessor(ctx context.Context, requests <-chan PersistRequest) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	finish := func() error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return bw.flush(shutdownCtx)
	}
	for {
		select {
		case <-ctx.Done():
			return finish()
		case request, ok := <-requests:
			if !ok {
				return finish()
			}
			if request.Result == nil {
				return fmt.Errorf("PersistRequest sem canal Result")
			}
			bw.batch = append(bw.batch, request)
			if len(bw.batch) >= bw.batchSize {
				// O consumidor recebe a falha e interrompe o consumo sem ACK.
				_ = bw.flush(ctx)
				ticker.Reset(2 * time.Second)
			}
		case <-ticker.C:
			_ = bw.flush(ctx)
		}
	}
}

func (bw *BatchWorker) flush(ctx context.Context) error {
	if len(bw.batch) == 0 {
		return nil
	}
	flushCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := bw.persist(flushCtx)
	for _, request := range bw.batch {
		if err == nil {
			observability.Trade("settlement_confirmed", request.Trade)
		} else {
			observability.Trade("settlement_error", request.Trade)
		}
		request.Result <- PersistResult{TradeID: request.Trade.IdTrade, Err: err}
	}
	// O lote foi concluído ou devolvido ao consumidor. Não reter cópias para
	// retry interno: mensagens sem ACK continuam sob responsabilidade do broker.
	for i := range bw.batch {
		bw.batch[i] = PersistRequest{}
	}
	bw.batch = bw.batch[:0]
	return err
}

func (bw *BatchWorker) persist(ctx context.Context) error {
	tx, err := bw.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abrir transação: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	for _, request := range bw.batch {
		if err := persistTrade(ctx, tx, request.Trade); err != nil {
			return fmt.Errorf("persistir trade %s: %w", request.Trade.IdTrade, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit do lote: %w", err)
	}
	return nil
}

func persistTrade(ctx context.Context, tx pgx.Tx, t engine.Trade) error {
	if t.IdTrade == "" || t.IdBuyOrder == "" || t.IdSellOrder == "" ||
		t.IdBuy == "" || t.IdSell == "" || t.Ticker == "" ||
		t.QuantitySell <= 0 || t.PriceSell <= 0 || t.PriceBuy < t.PriceSell ||
		t.QuantitySell > math.MaxInt64/t.PriceSell || t.TradeAt.IsZero() {
		return fmt.Errorf("trade inválido ou custo fora de int64")
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return err
	}
	// O recibo e TODAS as movimentações são confirmados na mesma transação.
	// Em conflito, não executar nenhum UPDATE novamente.
	tag, err := tx.Exec(ctx, `INSERT INTO trade_persistence_receipts (trade_id, payload)
		VALUES ($1, $2::jsonb) ON CONFLICT (trade_id) DO NOTHING`, t.IdTrade, string(payload))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var same bool
		if err := tx.QueryRow(ctx, `SELECT payload = $2::jsonb
			FROM trade_persistence_receipts WHERE trade_id = $1`, t.IdTrade, string(payload)).Scan(&same); err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("TradeID reutilizado com dados diferentes")
		}
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO trades
		(trade_id, id_buy, id_sell, ticker, price, quantity, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		t.IdTrade, t.IdBuy, t.IdSell, t.Ticker, t.PriceSell, t.QuantitySell, t.TradeAt)
	if err != nil {
		return err
	}
	cost := t.QuantitySell * t.PriceSell
	// Verificar RowsAffected evita confirmar uma transferência incompleta.
	if err := execOne(ctx, tx, `UPDATE users SET saldo = saldo - $1
		WHERE id = $2 AND saldo >= $1`, cost, t.IdBuy); err != nil {
		return err
	}
	if err := execOne(ctx, tx, `UPDATE users SET saldo = saldo + $1 WHERE id = $2`, cost, t.IdSell); err != nil {
		return err
	}
	if err := execOne(ctx, tx, `UPDATE inventory SET quantity = quantity - $1
		WHERE user_id = $2 AND ticker = $3 AND quantity >= $1`, t.QuantitySell, t.IdSell, t.Ticker); err != nil {
		return err
	}
	if err := execOne(ctx, tx, `INSERT INTO inventory (user_id, ticker, quantity)
		VALUES ($1, $2, $3) ON CONFLICT (user_id, ticker)
		DO UPDATE SET quantity = inventory.quantity + EXCLUDED.quantity`, t.IdBuy, t.Ticker, t.QuantitySell); err != nil {
		return err
	}
	// This flag and the receipt/financial movements commit atomically. The
	// open quantities were already reduced by the matching journal.
	return execOne(ctx, tx, `UPDATE matching_outbox SET settled=TRUE
        WHERE trade_id=$1 AND payload=$2::jsonb AND settled=FALSE`, t.IdTrade, string(payload))
}

func execOne(ctx context.Context, tx pgx.Tx, query string, args ...any) error {
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("movimentação não afetou exatamente uma linha")
	}
	return nil
}
