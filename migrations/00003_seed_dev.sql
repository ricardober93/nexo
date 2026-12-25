-- +goose Up
INSERT INTO identity_tenants (id, name)
VALUES ('ten_dev', 'Development tenant')
ON CONFLICT (id) DO NOTHING;

INSERT INTO identity_merchants (id, tenant_id, name)
VALUES ('mer_dev', 'ten_dev', 'Development merchant')
ON CONFLICT (tenant_id, id) DO NOTHING;

-- +goose Down
DELETE FROM identity_merchants WHERE tenant_id = 'ten_dev' AND id = 'mer_dev';
DELETE FROM identity_tenants WHERE id = 'ten_dev';
