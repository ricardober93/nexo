// Package identitypostgres contains PostgreSQL adapters for the identity module.
package identitypostgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// MerchantDirectory answers whether a merchant belongs to a tenant. It
// implements the payments application port of the same name.
type MerchantDirectory struct {
	pool *pgxpool.Pool
}

// NewMerchantDirectory builds a directory over a pool.
func NewMerchantDirectory(pool *pgxpool.Pool) *MerchantDirectory {
	return &MerchantDirectory{pool: pool}
}

// Exists reports whether merchantID exists for tenantID.
func (d *MerchantDirectory) Exists(ctx context.Context, tenantID, merchantID string) (bool, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return false, err
	}
	var exists bool
	err := postgres.Querier(ctx, d.pool).QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM identity_merchants WHERE tenant_id = $1 AND id = $2)`,
		tenantID, merchantID,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check merchant existence: %w", err)
	}
	return exists, nil
}
