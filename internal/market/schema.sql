BEGIN;
SELECT pg_advisory_xact_lock(627102026);
CREATE TABLE IF NOT EXISTS assets (
    ticker TEXT PRIMARY KEY,
    name TEXT NOT NULL CHECK (name <> ''),
    reference_price BIGINT NOT NULL CHECK (reference_price > 0),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);
COMMIT;
