// Package identity adapts identity audit persistence to reconciliation.
package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/reconciliation/application"
)

// AuditRecorder records manual reconciliation resolutions in the identity
// audit log.
type AuditRecorder struct {
	recorder identityapplication.AuditRecorder
	ids      idgen.UUIDv7
}

// NewAuditRecorder builds the reconciliation audit adapter.
func NewAuditRecorder(recorder identityapplication.AuditRecorder) *AuditRecorder {
	return &AuditRecorder{recorder: recorder}
}

// Record writes an immutable audit entry with the resolution decision and
// reason.
func (r *AuditRecorder) Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, resolution, reason string) error {
	metadata, err := json.Marshal(map[string]string{"resolution": resolution, "reason": reason})
	if err != nil {
		return fmt.Errorf("encode reconciliation audit metadata: %w", err)
	}
	return r.recorder.Record(ctx, identitydomain.AuditRecord{
		ID:           r.ids.NewID("aud"),
		TenantID:     tenantID,
		Actor:        actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Metadata:     string(metadata),
		CreatedAt:    time.Now().UTC(),
	})
}

var _ application.AuditRecorder = (*AuditRecorder)(nil)
