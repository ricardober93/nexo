// Package identity adapts identity audit persistence to webhooks.
package identity

import (
	"context"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/webhooks/application"
)

// AuditRecorder writes webhook replay audit entries.
type AuditRecorder struct {
	recorder identityapplication.AuditRecorder
	ids      idgen.UUIDv7
}

// NewAuditRecorder builds the webhook audit adapter.
func NewAuditRecorder(recorder identityapplication.AuditRecorder) *AuditRecorder {
	return &AuditRecorder{recorder: recorder}
}

// Record writes one immutable audit record.
func (r *AuditRecorder) Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, metadata string) error {
	if metadata == "" {
		metadata = "{}"
	}
	return r.recorder.Record(ctx, identitydomain.AuditRecord{
		ID: r.ids.NewID("aud"), TenantID: tenantID, Actor: actor, Action: action,
		ResourceType: resourceType, ResourceID: resourceID, Metadata: metadata, CreatedAt: time.Now().UTC(),
	})
}

var _ application.AuditRecorder = (*AuditRecorder)(nil)
