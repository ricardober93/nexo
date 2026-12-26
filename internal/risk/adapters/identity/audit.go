// Package identity adapts the identity audit log to the risk module.
package identity

import (
	"context"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/risk/application"
)

// AuditRecorder records manual risk review resolutions in the immutable
// identity audit log.
type AuditRecorder struct {
	recorder identityapplication.AuditRecorder
	ids      idgen.UUIDv7
}

// NewAuditRecorder builds the risk audit adapter.
func NewAuditRecorder(recorder identityapplication.AuditRecorder) *AuditRecorder {
	return &AuditRecorder{recorder: recorder}
}

// Record writes an immutable audit entry with the review metadata.
func (r *AuditRecorder) Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, metadata string) error {
	if metadata == "" {
		metadata = "{}"
	}
	return r.recorder.Record(ctx, identitydomain.AuditRecord{
		ID:           r.ids.NewID("aud"),
		TenantID:     tenantID,
		Actor:        actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Metadata:     metadata,
		CreatedAt:    time.Now().UTC(),
	})
}

var _ application.AuditRecorder = (*AuditRecorder)(nil)
