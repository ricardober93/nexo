-- +goose Up
CREATE SCHEMA IF NOT EXISTS simulator;

CREATE TABLE simulator.simulator_operations (
    provider_id text NOT NULL,
    idempotency_key text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('AUTHORIZE', 'CAPTURE', 'CANCEL', 'REFUND')),
    request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    amount_minor bigint NOT NULL CHECK (amount_minor >= 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status text NOT NULL CHECK (status IN ('SUCCEEDED', 'FAILED', 'UNKNOWN')),
    provider_reference text NOT NULL DEFAULT '',
    failure_class text NOT NULL DEFAULT '',
    payment_id text NOT NULL DEFAULT '',
    refund_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (provider_id, idempotency_key)
);

CREATE INDEX simulator_operations_statement_idx
    ON simulator.simulator_operations (provider_id, created_at, idempotency_key);

CREATE TABLE simulator.simulator_faults (
    provider_id text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('AUTHORIZE', 'CAPTURE', 'CANCEL', 'REFUND')),
    mode text NOT NULL CHECK (mode IN ('DECLINE', 'UNAVAILABLE', 'DROP_RESPONSE', 'LATENCY')),
    remaining int NOT NULL DEFAULT 0 CHECK (remaining >= 0),
    latency_ms int NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    PRIMARY KEY (provider_id, operation)
);

-- +goose Down
DROP TABLE IF EXISTS simulator.simulator_faults;
DROP INDEX IF EXISTS simulator.simulator_operations_statement_idx;
DROP TABLE IF EXISTS simulator.simulator_operations;
DROP SCHEMA IF EXISTS simulator;
