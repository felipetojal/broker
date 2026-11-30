BEGIN;
SELECT pg_advisory_xact_lock(627102026);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS order_sequence BIGSERIAL;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS filled_quantity BIGINT NOT NULL DEFAULT 0 CHECK (filled_quantity >= 0);
CREATE TABLE IF NOT EXISTS matching_outbox (
    sequence BIGSERIAL UNIQUE NOT NULL,
    trade_id TEXT PRIMARY KEY,
    payload JSONB NOT NULL,
    settled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS matching_outbox_pending_idx
    ON matching_outbox(sequence) WHERE settled = FALSE;
COMMIT;