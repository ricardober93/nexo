-- +goose Up
CREATE TABLE risk_policies (
    id text NOT NULL,
    tenant_id text NOT NULL,
    version int NOT NULL CHECK (version >= 1),
    status text NOT NULL CHECK (status IN ('DRAFT', 'ACTIVE', 'ARCHIVED')),
    rules jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL,
    activated_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, version)
);

CREATE UNIQUE INDEX risk_policies_active_idx ON risk_policies (tenant_id) WHERE status = 'ACTIVE';

-- Default active policy for existing tenants: no rules configured means ALLOW.
-- The seed runs before enabling RLS so a non-superuser migration role is not
-- blocked by the tenant policy.
INSERT INTO risk_policies (id, tenant_id, version, status, rules, created_at, activated_at)
SELECT 'riskpol_default_' || id, id, 1, 'ACTIVE', '[]'::jsonb, now(), now()
FROM identity_tenants
ON CONFLICT DO NOTHING;

ALTER TABLE risk_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE risk_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY risk_policies_tenant_isolation ON risk_policies
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE risk_decisions (
    id text NOT NULL,
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    policy_id text NOT NULL,
    policy_version int NOT NULL,
    decision text NOT NULL CHECK (decision IN ('ALLOW', 'DENY', 'REVIEW')),
    explanations jsonb NOT NULL DEFAULT '[]'::jsonb,
    input jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, policy_id) REFERENCES risk_policies (tenant_id, id)
);

CREATE INDEX risk_decisions_payment_idx
    ON risk_decisions (tenant_id, payment_id, created_at DESC, id DESC);

ALTER TABLE risk_decisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE risk_decisions FORCE ROW LEVEL SECURITY;
CREATE POLICY risk_decisions_tenant_isolation ON risk_decisions
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

CREATE TABLE risk_reviews (
    tenant_id text NOT NULL,
    payment_id text NOT NULL,
    status text NOT NULL CHECK (status IN ('OPEN', 'APPROVED', 'REJECTED')),
    actor text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    resolved_at timestamptz,
    PRIMARY KEY (tenant_id, payment_id)
);

ALTER TABLE risk_reviews ENABLE ROW LEVEL SECURITY;
ALTER TABLE risk_reviews FORCE ROW LEVEL SECURITY;
CREATE POLICY risk_reviews_tenant_isolation ON risk_reviews
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS risk_reviews_tenant_isolation ON risk_reviews;
ALTER TABLE risk_reviews NO FORCE ROW LEVEL SECURITY;
ALTER TABLE risk_reviews DISABLE ROW LEVEL SECURITY;
DROP TABLE IF EXISTS risk_reviews;

DROP POLICY IF EXISTS risk_decisions_tenant_isolation ON risk_decisions;
ALTER TABLE risk_decisions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE risk_decisions DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS risk_decisions_payment_idx;
DROP TABLE IF EXISTS risk_decisions;

DROP POLICY IF EXISTS risk_policies_tenant_isolation ON risk_policies;
ALTER TABLE risk_policies NO FORCE ROW LEVEL SECURITY;
ALTER TABLE risk_policies DISABLE ROW LEVEL SECURITY;
DROP INDEX IF EXISTS risk_policies_active_idx;
DROP TABLE IF EXISTS risk_policies;
