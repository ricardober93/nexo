package identitypostgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

// AuditRecorder persists immutable audit records in PostgreSQL.
type AuditRecorder struct {
	pool *pgxpool.Pool
}

// NewAuditRecorder builds an audit recorder over a pgx pool.
func NewAuditRecorder(pool *pgxpool.Pool) *AuditRecorder {
	return &AuditRecorder{pool: pool}
}

// Record inserts one audit record.
func (r *AuditRecorder) Record(ctx context.Context, rec identitydomain.AuditRecord) error {
	if err := postgres.RequireTenant(rec.TenantID); err != nil {
		return err
	}
	metadata := rec.Metadata
	if metadata == "" {
		metadata = "{}"
	}
	_, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO identity_audit_records (
			id, tenant_id, actor, action, resource_type, resource_id, metadata, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)`,
		rec.ID, rec.TenantID, rec.Actor, rec.Action, rec.ResourceType, rec.ResourceID, metadata, rec.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	return nil
}

var _ identityapplication.AuditRecorder = (*AuditRecorder)(nil)
