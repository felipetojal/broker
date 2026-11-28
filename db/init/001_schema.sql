\set ON_ERROR_STOP on
BEGIN;

-- Serializa reaplicações deste schema. Tudo é confirmado junto ou revertido.
SELECT pg_advisory_xact_lock(627102026);

CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    saldo BIGINT NOT NULL DEFAULT 0 CHECK (saldo >= 0)
);

CREATE TABLE IF NOT EXISTS inventory (
    user_id TEXT NOT NULL REFERENCES users(id),
    ticker TEXT NOT NULL CHECK (ticker <> ''),
    quantity BIGINT NOT NULL DEFAULT 0 CHECK (quantity >= 0),
    PRIMARY KEY (user_id, ticker)
);

CREATE TABLE IF NOT EXISTS orders (
    id TEXT PRIMARY KEY,
    id_user TEXT NOT NULL REFERENCES users(id),
    ticker TEXT NOT NULL CHECK (ticker <> ''),
    price BIGINT NOT NULL CHECK (price > 0),
    quantity BIGINT NOT NULL CHECK (quantity >= 0),
    order_side SMALLINT NOT NULL CHECK (order_side IN (1, 2)),
    is_canceled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS trades (
    id BIGSERIAL PRIMARY KEY,
    trade_id TEXT,
    id_buy TEXT NOT NULL REFERENCES users(id),
    id_sell TEXT NOT NULL REFERENCES users(id),
    ticker TEXT NOT NULL CHECK (ticker <> ''),
    price BIGINT NOT NULL CHECK (price > 0),
    quantity BIGINT NOT NULL CHECK (quantity > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Compatibilidade com as tabelas já criadas nesta conversa.
ALTER TABLE trades ADD COLUMN IF NOT EXISTS trade_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS trades_trade_id_unique ON trades (trade_id);

-- Utilizada pelo worker corrigido: recibo e movimentações na mesma transação.
CREATE TABLE IF NOT EXISTS trade_persistence_receipts (
    trade_id TEXT PRIMARY KEY,
    payload JSONB NOT NULL,
    persisted_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS orders_open_ticker_idx
    ON orders (ticker, created_at, id)
    WHERE is_canceled = FALSE AND quantity > 0;

CREATE INDEX IF NOT EXISTS trades_ticker_created_at_idx
    ON trades (ticker, created_at);

COMMIT;
