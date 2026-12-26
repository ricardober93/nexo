-- +goose Up
CREATE TABLE reconciliation_runs (
    id text NOT NULL,
    tenant_id text NOT NULL,
    provider_id text NOT NULL,
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('PENDING', 'RUNNING', 'COMPLETED', 'FAILED')),
    checked int NOT NULL DEFAULT 0 CHECK (checked >= 0),
    matched int NOT NULL DEFAULT 0 CHECK (matched >= 0),
    discrepancy_count int NOT NULL DEFAULT 0 CHECK (discrepancy_count >= 0),
    error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    started_at timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    CHECK (period_end >= period_start)
);

CREATE INDEX reconciliation_runs_pending_idx
    ON reconciliation_runs (created_at ASC, id ASC)
    WHERE status = 'PENDING';

CREATE INDEX reconciliation_runs_tenant_created_idx
    ON reconciliation_runs (tenant_id, created_at DESC, id DESC);

CREATE TABLE reconciliation_external_operations (
    tenant_id text NOT NULL,
    run_id text NOT NULL,
    provider_id text NOT NULL,
    provider_reference text NOT NULL DEFAULT '',
    idempotency_key text NOT NULL,
    operation text NOT NULL,
    status text NOT NULL,
    amount_minor bigint NOT NULL CHECK (amount_minor >= 0),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    occurred_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, run_id, provider_id, idempotency_key),
    FOREIGN KEY (tenant_id, run_id) REFERENCES reconciliation_runs (tenant_id, id)
);

CREATE TABLE reconciliation_discrepancies (
    id text NOT NULL,
    tenant_id text NOT NULL,
    run_id text NOT NULL,
    provider_id text NOT NULL,
    payment_id text NOT NULL DEFAULT '',
    external_ref text NOT NULL,
    internal_ref text NOT NULL DEFAULT '',
    type text NOT NULL CHECK (type IN (
        'MISSING_INTERNAL', 'MISSING_EXTERNAL', 'AMOUNT_MISMATCH',
        'CURRENCY_MISMATCH', 'STATUS_MISMATCH'
    )),
    status text NOT NULL CHECK (status IN ('OPEN', 'RESOLVED_AUTO', 'RESOLVED_MANUAL')),
    resolution text NOT NULL DEFAULT '',
    resolved_by text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    resolved_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, run_id) REFERENCES reconciliation_runs (tenant_id, id)
);

CREATE UNIQUE INDEX reconciliation_discrepancies_open_idx
    ON reconciliation_discrepancies (tenant_id, provider_id, external_ref, type)
    WHERE status = 'OPEN';

CREATE INDEX reconciliation_discrepancies_list_idx
    ON reconciliation_discrepancies (tenant_id, created_at ASC, id ASC);

ALTER TABLE reconciliation_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_runs FORCE ROW LEVEL SECURITY;
CREATE POLICY reconciliation_runs_tenant_isolation ON reconciliation_runs
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE reconciliation_external_operations ENABLE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_external_operations FORCE ROW LEVEL SECURITY;
CREATE POLICY reconciliation_external_operations_tenant_isolation ON reconciliation_external_operations
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE reconciliation_discrepancies ENABLE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_discrepancies FORCE ROW LEVEL SECURITY;
CREATE POLICY reconciliation_discrepancies_tenant_isolation ON reconciliation_discrepancies
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS reconciliation_discrepancies_tenant_isolation ON reconciliation_discrepancies;
ALTER TABLE reconciliation_discrepancies NO FORCE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_discrepancies DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS reconciliation_external_operations_tenant_isolation ON reconciliation_external_operations;
ALTER TABLE reconciliation_external_operations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_external_operations DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS reconciliation_runs_tenant_isolation ON reconciliation_runs;
ALTER TABLE reconciliation_runs NO FORCE ROW LEVEL SECURITY;
ALTER TABLE reconciliation_runs DISABLE ROW LEVEL SECURITY;

DROP INDEX IF EXISTS reconciliation_discrepancies_list_idx;
DROP INDEX IF EXISTS reconciliation_discrepancies_open_idx;
DROP TABLE IF EXISTS reconciliation_discrepancies;
DROP TABLE IF EXISTS reconciliation_external_operations;
DROP INDEX IF EXISTS reconciliation_runs_tenant_created_idx;
DROP INDEX IF EXISTS reconciliation_runs_pending_idx;
DROP TABLE IF EXISTS reconciliation_runs;
