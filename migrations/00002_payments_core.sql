-- +goose Up
CREATE TABLE payments_payment_intents (
    id text NOT NULL,
    tenant_id text NOT NULL,
    merchant_id text NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status text NOT NULL CHECK (status IN (
        'CREATED', 'PROCESSING', 'AUTHORIZED', 'CAPTURED', 'FAILED',
        'CANCELED', 'UNKNOWN', 'PARTIALLY_REFUNDED', 'REFUNDED'
    )),
    captured_minor bigint NOT NULL DEFAULT 0 CHECK (captured_minor >= 0),
    refunded_minor bigint NOT NULL DEFAULT 0 CHECK (refunded_minor >= 0),
    reference text NOT NULL DEFAULT '',
    version bigint NOT NULL CHECK (version >= 1),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    CHECK (captured_minor <= amount_minor),
    CHECK (refunded_minor <= captured_minor)
);

CREATE INDEX payments_payment_intents_tenant_created_idx
    ON payments_payment_intents (tenant_id, created_at DESC, id DESC);

CREATE TABLE payments_attempts (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    provider_id text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('AUTHORIZE', 'CAPTURE', 'CANCEL')),
    status text NOT NULL CHECK (status IN ('PENDING', 'SUCCEEDED', 'FAILED', 'UNKNOWN')),
    provider_reference text NOT NULL DEFAULT '',
    failure_class text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, payment_id) REFERENCES payments_payment_intents (tenant_id, id)
);

CREATE INDEX payments_attempts_payment_idx
    ON payments_attempts (tenant_id, payment_id, created_at, id);

CREATE TABLE payments_status_history (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    attempt_id text NOT NULL DEFAULT '',
    from_status text NOT NULL DEFAULT '',
    to_status text NOT NULL,
    reason text NOT NULL,
    occurred_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, payment_id) REFERENCES payments_payment_intents (tenant_id, id)
);

CREATE INDEX payments_status_history_payment_idx
    ON payments_status_history (tenant_id, payment_id, occurred_at, id);

-- +goose Down
DROP TABLE IF EXISTS payments_status_history;
DROP TABLE IF EXISTS payments_attempts;
DROP TABLE IF EXISTS payments_payment_intents;
