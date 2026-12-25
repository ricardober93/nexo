-- +goose Up
CREATE TABLE payments_idempotency_keys (
    tenant_id text NOT NULL,
    operation text NOT NULL,
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    state text NOT NULL CHECK (state IN ('IN_PROGRESS', 'COMPLETED')),
    response_status int NOT NULL DEFAULT 0,
    response_content_type text NOT NULL DEFAULT '',
    response_body bytea NOT NULL DEFAULT ''::bytea,
    resource_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    completed_at timestamptz,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, operation, idempotency_key),
    CHECK (state <> 'COMPLETED' OR (response_status > 0 AND completed_at IS NOT NULL))
);

CREATE INDEX payments_idempotency_keys_in_progress_idx
    ON payments_idempotency_keys (state, created_at)
    WHERE state = 'IN_PROGRESS';

-- +goose Down
DROP TABLE IF EXISTS payments_idempotency_keys;
