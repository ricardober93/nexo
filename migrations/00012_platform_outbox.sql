-- +goose Up
-- Transactional outbox for confirmed domain events. The relay to Kafka and the
-- AsyncAPI contract arrive with event-driven-architecture; this phase only
-- persists refund events in the same transaction as the payment state change.
CREATE TABLE platform_outbox (
    id text PRIMARY KEY,
    tenant_id text NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id text NOT NULL,
    event_type text NOT NULL,
    event_version text NOT NULL,
    payload jsonb NOT NULL,
    trace_parent text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    published_at timestamptz,
    attempts int NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz,
    last_error text NOT NULL DEFAULT ''
);

CREATE INDEX platform_outbox_pending_idx
    ON platform_outbox (created_at ASC, id ASC)
    WHERE published_at IS NULL;

CREATE INDEX platform_outbox_aggregate_idx
    ON platform_outbox (tenant_id, aggregate_type, aggregate_id, created_at ASC, id ASC);

ALTER TABLE platform_outbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE platform_outbox FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_outbox_tenant_isolation ON platform_outbox
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS platform_outbox_tenant_isolation ON platform_outbox;
ALTER TABLE platform_outbox NO FORCE ROW LEVEL SECURITY;
ALTER TABLE platform_outbox DISABLE ROW LEVEL SECURITY;

DROP INDEX IF EXISTS platform_outbox_aggregate_idx;
DROP INDEX IF EXISTS platform_outbox_pending_idx;
DROP TABLE IF EXISTS platform_outbox;
