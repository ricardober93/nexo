package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	identityapplication "github.com/ricardober93/nexo/internal/identity/application"
	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
	"github.com/ricardober93/nexo/internal/platform/idgen"
)

// AuditEntry is one replay or redrive audit record.
type AuditEntry struct {
	TenantID     string
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Metadata     string
}

// AuditRecorder persists replay and redrive audit entries.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) error
}

// IdentityAuditRecorder adapts identity audit persistence.
type IdentityAuditRecorder struct {
	recorder identityapplication.AuditRecorder
	ids      idgen.UUIDv7
}

// NewIdentityAuditRecorder builds an inbox audit recorder.
func NewIdentityAuditRecorder(recorder identityapplication.AuditRecorder) *IdentityAuditRecorder {
	return &IdentityAuditRecorder{recorder: recorder}
}

// Record writes one immutable audit entry.
func (r *IdentityAuditRecorder) Record(ctx context.Context, entry AuditEntry) error {
	metadata := entry.Metadata
	if metadata == "" {
		metadata = "{}"
	}
	return r.recorder.Record(ctx, identitydomain.AuditRecord{
		ID:           r.ids.NewID("aud"),
		TenantID:     entry.TenantID,
		Actor:        entry.Actor,
		Action:       entry.Action,
		ResourceType: entry.ResourceType,
		ResourceID:   entry.ResourceID,
		Metadata:     metadata,
		CreatedAt:    time.Now().UTC(),
	})
}

// EncodeAuditMetadata serializes replay/redrive metadata.
func EncodeAuditMetadata(values map[string]any) (string, error) {
	raw, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("encode audit metadata: %w", err)
	}
	return string(raw), nil
}
