-- +goose Up
CREATE TABLE identity_memberships (
    tenant_id text NOT NULL REFERENCES identity_tenants (id) ON DELETE CASCADE,
    subject text NOT NULL,
    role text NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
    PRIMARY KEY (tenant_id, subject, role)
);

CREATE TABLE identity_api_keys (
    id text NOT NULL,
    tenant_id text NOT NULL REFERENCES identity_tenants (id) ON DELETE CASCADE,
    merchant_id text NOT NULL,
    name text NOT NULL,
    prefix text NOT NULL,
    secret_hash bytea NOT NULL CHECK (octet_length(secret_hash) = 48),
    scopes text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (id),
    UNIQUE (prefix),
    FOREIGN KEY (tenant_id, merchant_id) REFERENCES identity_merchants (tenant_id, id)
);

CREATE INDEX identity_api_keys_tenant_created_idx
    ON identity_api_keys (tenant_id, created_at DESC, id);

CREATE TABLE identity_audit_records (
    id text NOT NULL,
    tenant_id text NOT NULL REFERENCES identity_tenants (id) ON DELETE CASCADE,
    actor text NOT NULL,
    action text NOT NULL,
    resource_type text NOT NULL,
    resource_id text NOT NULL,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX identity_audit_records_tenant_created_idx
    ON identity_audit_records (tenant_id, created_at DESC, id);

-- +goose StatementBegin
CREATE FUNCTION identity_audit_records_reject_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'identity_audit_records is append-only';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER identity_audit_records_immutable
BEFORE UPDATE OR DELETE ON identity_audit_records
FOR EACH ROW EXECUTE FUNCTION identity_audit_records_reject_mutation();

INSERT INTO identity_memberships (tenant_id, subject, role)
VALUES ('ten_dev', 'dev', 'admin')
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TRIGGER IF EXISTS identity_audit_records_immutable ON identity_audit_records;
DROP FUNCTION IF EXISTS identity_audit_records_reject_mutation();
DROP TABLE IF EXISTS identity_audit_records;
DROP INDEX IF EXISTS identity_api_keys_tenant_created_idx;
DROP TABLE IF EXISTS identity_api_keys;
DROP TABLE IF EXISTS identity_memberships;
