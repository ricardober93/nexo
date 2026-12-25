-- +goose Up
-- Row level security is the second line of defense: repositories always filter
-- explicitly by tenant_id, and RLS prevents rows from leaking if a filter is
-- ever missed. app.tenant_id is set per transaction with set_config(..., true)
-- by postgres.UnitOfWork.WithinTenantTx.

ALTER TABLE identity_merchants ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity_merchants FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_merchants_tenant_isolation ON identity_merchants
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE identity_memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity_memberships FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_memberships_tenant_isolation ON identity_memberships
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE identity_api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity_api_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_api_keys_tenant_isolation ON identity_api_keys
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE identity_audit_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity_audit_records FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_audit_records_tenant_isolation ON identity_audit_records
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE payments_payment_intents ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_payment_intents FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_payment_intents_tenant_isolation ON payments_payment_intents
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE payments_attempts ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_attempts FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_attempts_tenant_isolation ON payments_attempts
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE payments_status_history ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_status_history FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_status_history_tenant_isolation ON payments_status_history
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE payments_idempotency_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_idempotency_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_idempotency_keys_tenant_isolation ON payments_idempotency_keys
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE payments_provider_operations ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments_provider_operations FORCE ROW LEVEL SECURITY;
CREATE POLICY payments_provider_operations_tenant_isolation ON payments_provider_operations
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- API key authentication happens before the tenant is known: the raw key
-- embeds a globally unique key id. This SECURITY DEFINER function resolves the
-- key row without weakening the RLS policy on identity_api_keys.
-- +goose StatementBegin
CREATE FUNCTION identity_resolve_api_key(p_key_id text)
RETURNS TABLE (
    id text,
    tenant_id text,
    merchant_id text,
    name text,
    prefix text,
    secret_hash bytea,
    scopes text[],
    created_at timestamptz,
    revoked_at timestamptz,
    last_used_at timestamptz
) AS $$
    SELECT id, tenant_id, merchant_id, name, prefix, secret_hash, scopes,
           created_at, revoked_at, last_used_at
    FROM identity_api_keys
    WHERE id = p_key_id;
$$ LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION identity_resolve_api_key(text) FROM PUBLIC;

-- +goose Down
DROP FUNCTION IF EXISTS identity_resolve_api_key(text);

DROP POLICY IF EXISTS payments_provider_operations_tenant_isolation ON payments_provider_operations;
ALTER TABLE payments_provider_operations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_provider_operations DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS payments_idempotency_keys_tenant_isolation ON payments_idempotency_keys;
ALTER TABLE payments_idempotency_keys NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_idempotency_keys DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS payments_status_history_tenant_isolation ON payments_status_history;
ALTER TABLE payments_status_history NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_status_history DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS payments_attempts_tenant_isolation ON payments_attempts;
ALTER TABLE payments_attempts NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_attempts DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS payments_payment_intents_tenant_isolation ON payments_payment_intents;
ALTER TABLE payments_payment_intents NO FORCE ROW LEVEL SECURITY;
ALTER TABLE payments_payment_intents DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS identity_audit_records_tenant_isolation ON identity_audit_records;
ALTER TABLE identity_audit_records NO FORCE ROW LEVEL SECURITY;
ALTER TABLE identity_audit_records DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS identity_api_keys_tenant_isolation ON identity_api_keys;
ALTER TABLE identity_api_keys NO FORCE ROW LEVEL SECURITY;
ALTER TABLE identity_api_keys DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS identity_memberships_tenant_isolation ON identity_memberships;
ALTER TABLE identity_memberships NO FORCE ROW LEVEL SECURITY;
ALTER TABLE identity_memberships DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS identity_merchants_tenant_isolation ON identity_merchants;
ALTER TABLE identity_merchants NO FORCE ROW LEVEL SECURITY;
ALTER TABLE identity_merchants DISABLE ROW LEVEL SECURITY;
