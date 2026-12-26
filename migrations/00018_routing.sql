-- +goose Up
CREATE TABLE routing_policies (
    id text NOT NULL,
    tenant_id text NOT NULL,
    version int NOT NULL CHECK (version >= 1),
    status text NOT NULL CHECK (status IN ('DRAFT', 'ACTIVE', 'ARCHIVED')),
    strategy text NOT NULL CHECK (strategy IN ('COST', 'LATENCY', 'SUCCESS_RATE')),
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL,
    activated_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, version)
);

CREATE UNIQUE INDEX routing_policies_active_idx ON routing_policies (tenant_id) WHERE status = 'ACTIVE';

-- Default active policy for existing tenants. The seed runs before enabling
-- RLS so a non-superuser migration role is not blocked by the tenant policy.
INSERT INTO routing_policies (id, tenant_id, version, status, strategy, config, created_at, activated_at)
SELECT 'rpol_default_' || id, id, 1, 'ACTIVE', 'COST', '{}'::jsonb, now(), now()
FROM identity_tenants
ON CONFLICT DO NOTHING;

ALTER TABLE routing_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE routing_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY routing_policies_tenant_isolation ON routing_policies
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE routing_decisions (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    operation text NOT NULL,
    policy_id text NOT NULL,
    policy_version int NOT NULL,
    selected_provider_id text NOT NULL,
    ranked jsonb NOT NULL,
    excluded jsonb NOT NULL,
    explanation text NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, policy_id) REFERENCES routing_policies (tenant_id, id)
);

CREATE INDEX routing_decisions_payment_idx
    ON routing_decisions (tenant_id, payment_id, created_at DESC, id DESC);

ALTER TABLE routing_decisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE routing_decisions FORCE ROW LEVEL SECURITY;
CREATE POLICY routing_decisions_tenant_isolation ON routing_decisions
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS routing_decisions_tenant_isolation ON routing_decisions;
ALTER TABLE routing_decisions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE routing_decisions DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS routing_decisions_payment_idx;
DROP TABLE IF EXISTS routing_decisions;

DROP POLICY IF EXISTS routing_policies_tenant_isolation ON routing_policies;
ALTER TABLE routing_policies NO FORCE ROW LEVEL SECURITY;
ALTER TABLE routing_policies DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS routing_policies_active_idx;
DROP TABLE IF EXISTS routing_policies;
