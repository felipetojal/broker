package market

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Sync grava o catálogo: os tickers configurados ficam ativos e os demais,
// inativos. Nome e preço de referência já gravados são preservados.
func Sync(ctx context.Context, pool *pgxpool.Pool, tickers []string, referencePrice int64) ([]Asset, error) {
	if referencePrice <= 0 {
		return nil, fmt.Errorf("preço de referência deve ser positivo")
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("criar tabela de ativos: %w", err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `UPDATE assets SET active=FALSE WHERE NOT (ticker = ANY($1::text[]))`, tickers); err != nil {
		return nil, err
	}
	for _, ticker := range tickers {
		a := newAsset(ticker, referencePrice)
		if _, err := tx.Exec(ctx, `INSERT INTO assets(ticker,name,reference_price) VALUES($1,$2,$3)
			ON CONFLICT(ticker) DO UPDATE SET active=TRUE`, a.Ticker, a.Name, a.ReferencePrice); err != nil {
			return nil, err
		}
	}
	rows, err := tx.Query(ctx, `SELECT ticker,name,reference_price FROM assets WHERE active ORDER BY ticker`)
	if err != nil {
		return nil, err
	}
	assets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Asset])
	if err != nil {
		return nil, err
	}
	return assets, tx.Commit(ctx)
}

// RoutingTickers acrescenta aos ativos configurados aqueles que ainda têm
// ordens abertas ou execuções pendentes. A fila precisa receber esses negócios
// mesmo depois que o ativo sai da configuração.
func RoutingTickers(ctx context.Context, pool *pgxpool.Pool, configured []string) ([]string, error) {
	rows, err := pool.Query(ctx, `SELECT ticker FROM orders WHERE quantity > 0 AND is_canceled = FALSE
		UNION SELECT payload->>'ticker' FROM matching_outbox WHERE settled = FALSE`)
	if err != nil {
		return nil, err
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var result []string
	for _, ticker := range append(append([]string{}, configured...), stored...) {
		if ticker != "" && !seen[ticker] {
			seen[ticker] = true
			result = append(result, ticker)
		}
	}
	return result, nil
}

type tradeStats struct {
	LastPrice, Volume, Trades int64
}

// Estatísticas das negociações já liquidadas e gravadas.
func loadStats(ctx context.Context, pool *pgxpool.Pool) (map[string]tradeStats, error) {
	rows, err := pool.Query(ctx, `SELECT a.ticker, last.price, total.volume, total.trades
		FROM assets a
		CROSS JOIN LATERAL (SELECT COALESCE(SUM(quantity),0)::bigint AS volume, COUNT(*) AS trades
			FROM trades WHERE ticker = a.ticker) total
		CROSS JOIN LATERAL (SELECT price FROM trades WHERE ticker = a.ticker
			ORDER BY created_at DESC, id DESC LIMIT 1) last
		WHERE a.active`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]tradeStats{}
	for rows.Next() {
		var ticker string
		var s tradeStats
		if err := rows.Scan(&ticker, &s.LastPrice, &s.Volume, &s.Trades); err != nil {
			return nil, err
		}
		result[ticker] = s
	}
	return result, rows.Err()
}
