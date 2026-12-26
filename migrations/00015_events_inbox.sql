-- +goose Up
CREATE TABLE platform_inbox (
    consumer text NOT NULL,
    event_id text NOT NULL,
    tenant_id text NOT NULL,
    processed_at timestamptz NOT NULL,
    PRIMARY KEY (consumer, event_id)
);

CREATE INDEX platform_inbox_tenant_idx ON platform_inbox (tenant_id, processed_at ASC);

ALTER TABLE platform_inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE platform_inbox FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_inbox_tenant_isolation ON platform_inbox
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE platform_dlq (
    id text NOT NULL,
    tenant_id text NOT NULL,
    consumer text NOT NULL,
    event_id text NOT NULL,
    topic text NOT NULL,
    payload jsonb NOT NULL,
    reason text NOT NULL,
    attempts int NOT NULL CHECK (attempts >= 0),
    created_at timestamptz NOT NULL,
    redriven_at timestamptz,
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX platform_dlq_pending_idx ON platform_dlq (tenant_id, created_at ASC, id ASC)
    WHERE redriven_at IS NULL;

ALTER TABLE platform_dlq ENABLE ROW LEVEL SECURITY;
ALTER TABLE platform_dlq FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_dlq_tenant_isolation ON platform_dlq
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE payment_projection (
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    merchant_id text NOT NULL DEFAULT '',
    status text NOT NULL,
    amount_minor bigint NOT NULL DEFAULT 0,
    currency char(3) NOT NULL DEFAULT 'EUR',
    last_event_id text NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, payment_id)
);

ALTER TABLE payment_projection ENABLE ROW LEVEL SECURITY;
ALTER TABLE payment_projection FORCE ROW LEVEL SECURITY;
CREATE POLICY payment_projection_tenant_isolation ON payment_projection
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE webhooks_endpoints (
    id text NOT NULL,
    tenant_id text NOT NULL,
    merchant_id text NOT NULL,
    url text NOT NULL,
    event_types text[] NOT NULL,
    secret_ciphertext bytea NOT NULL,
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL,
    deleted_at timestamptz,
    PRIMARY KEY (tenant_id, id)
);

ALTER TABLE webhooks_endpoints ENABLE ROW LEVEL SECURITY;
ALTER TABLE webhooks_endpoints FORCE ROW LEVEL SECURITY;
CREATE POLICY webhooks_endpoints_tenant_isolation ON webhooks_endpoints
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE webhooks_deliveries (
    id text NOT NULL,
    tenant_id text NOT NULL,
    endpoint_id text NOT NULL,
    event_id text NOT NULL,
    event_type text NOT NULL,
    payload jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('PENDING', 'DELIVERED', 'DEAD')),
    attempts int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL,
    last_status_code int NOT NULL DEFAULT 0,
    last_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    delivered_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (endpoint_id, event_id),
    FOREIGN KEY (tenant_id, endpoint_id) REFERENCES webhooks_endpoints (tenant_id, id)
);

CREATE INDEX webhooks_deliveries_pending_idx
    ON webhooks_deliveries (next_attempt_at ASC, created_at ASC, id ASC)
    WHERE status = 'PENDING';

ALTER TABLE webhooks_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE webhooks_deliveries FORCE ROW LEVEL SECURITY;
CREATE POLICY webhooks_deliveries_tenant_isolation ON webhooks_deliveries
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS webhooks_deliveries_tenant_isolation ON webhooks_deliveries;
ALTER TABLE webhooks_deliveries NO FORCE ROW LEVEL SECURITY;
ALTER TABLE webhooks_deliveries DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS webhooks_deliveries_pending_idx;
DROP TABLE IF EXISTS webhooks_deliveries;

DROP POLICY IF EXISTS webhooks_endpoints_tenant_isolation ON webhooks_endpoints;
ALTER TABLE webhooks_endpoints NO FORCE ROW LEVEL SECURITY;
ALTER TABLE webhooks_endpoints DISABLE ROW LEVEL SECURITY;
DROP TABLE IF EXISTS webhooks_endpoints;

DROP POLICY IF EXISTS payment_projection_tenant_isolation ON payment_projection;
ALTER TABLE payment_projection NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payment_projection DISABLE ROW LEVEL SECURITY;
DROP TABLE IF EXISTS payment_projection;

DROP POLICY IF EXISTS platform_dlq_tenant_isolation ON platform_dlq;
ALTER TABLE platform_dlq NO FORCE ROW LEVEL SECURITY;
ALTER TABLE platform_dlq DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS platform_dlq_pending_idx;
DROP TABLE IF EXISTS platform_dlq;

DROP POLICY IF EXISTS platform_inbox_tenant_isolation ON platform_inbox;
ALTER TABLE platform_inbox NO FORCE ROW LEVEL SECURITY;
ALTER TABLE platform_inbox DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS platform_inbox_tenant_idx;
DROP TABLE IF EXISTS platform_inbox;
