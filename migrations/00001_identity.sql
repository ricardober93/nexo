-- +goose Up
CREATE TABLE identity_tenants (
    id text PRIMARY KEY,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE identity_merchants (
    id text NOT NULL,
    tenant_id text NOT NULL REFERENCES identity_tenants (id) ON DELETE CASCADE,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, id)
);

-- +goose Down
DROP TABLE IF EXISTS identity_merchants;
DROP TABLE IF EXISTS identity_tenants;
