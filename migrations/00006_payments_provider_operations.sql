-- +goose Up
ALTER TABLE payments_idempotency_keys
    ADD COLUMN owner_id text NOT NULL DEFAULT '',
    ADD COLUMN lease_expires_at timestamptz,
    ADD COLUMN attempts int NOT NULL DEFAULT 0 CHECK (attempts >= 0);

CREATE INDEX payments_idempotency_keys_expired_lease_idx
    ON payments_idempotency_keys (lease_expires_at, created_at)
    WHERE state = 'IN_PROGRESS';

CREATE TABLE payments_provider_operations (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    attempt_id text NOT NULL,
    provider_id text NOT NULL,
    type text NOT NULL CHECK (type IN ('AUTHORIZE', 'CAPTURE', 'CANCEL')),
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    state text NOT NULL CHECK (state IN ('PENDING', 'SUCCEEDED', 'FAILED', 'UNKNOWN')),
    provider_reference text NOT NULL DEFAULT '',
    error_class text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (provider_id, idempotency_key),
    FOREIGN KEY (tenant_id, payment_id) REFERENCES payments_payment_intents (tenant_id, id),
    FOREIGN KEY (tenant_id, attempt_id) REFERENCES payments_attempts (tenant_id, id),
    CHECK (state = 'PENDING' OR finished_at IS NOT NULL)
);

CREATE INDEX payments_provider_operations_pending_idx
    ON payments_provider_operations (tenant_id, payment_id)
    WHERE state = 'PENDING';

-- +goose Down
DROP TABLE IF EXISTS payments_provider_operations;
DROP INDEX IF EXISTS payments_idempotency_keys_expired_lease_idx;
ALTER TABLE payments_idempotency_keys
    DROP COLUMN IF EXISTS attempts,
    DROP COLUMN IF EXISTS lease_expires_at,
    DROP COLUMN IF EXISTS owner_id;
