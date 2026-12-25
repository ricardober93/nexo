-- +goose Up
ALTER TABLE payments_payment_intents
    ADD COLUMN refunded_reserved_minor bigint NOT NULL DEFAULT 0
        CHECK (refunded_reserved_minor >= 0);

-- Last line of defense for concurrent refund reservations: the sum of settled
-- and reserved refunds can never exceed the captured amount.
ALTER TABLE payments_payment_intents
    ADD CONSTRAINT payments_payment_intents_refunded_within_captured_check
        CHECK (refunded_minor + refunded_reserved_minor <= captured_minor);

CREATE TABLE payments_refunds (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    provider_id text NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status text NOT NULL CHECK (status IN ('PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED', 'UNKNOWN')),
    provider_reference text NOT NULL DEFAULT '',
    failure_class text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, payment_id) REFERENCES payments_payment_intents (tenant_id, id)
);

CREATE INDEX payments_refunds_payment_idx
    ON payments_refunds (tenant_id, payment_id, created_at ASC, id ASC);

CREATE INDEX payments_refunds_open_idx
    ON payments_refunds (tenant_id, status)
    WHERE status IN ('PROCESSING', 'UNKNOWN');

ALTER TABLE payments_refunds ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_refunds FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_refunds_tenant_isolation ON payments_refunds
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS payments_refunds_tenant_isolation ON payments_refunds;
ALTER TABLE payments_refunds NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_refunds DISABLE ROW LEVEL SECURITY;

DROP INDEX IF EXISTS payments_refunds_open_idx;
DROP INDEX IF EXISTS payments_refunds_payment_idx;
DROP TABLE IF EXISTS payments_refunds;

ALTER TABLE payments_payment_intents
    DROP CONSTRAINT IF EXISTS payments_payment_intents_refunded_within_captured_check,
    DROP COLUMN IF EXISTS refunded_reserved_minor;
