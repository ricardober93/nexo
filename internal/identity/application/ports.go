package application

import (
	"context"
	"time"

	identitydomain "github.com/ricardober93/nexo/internal/identity/domain"
)

// TokenVerifier validates an operator JWT and resolves its principal.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (identitydomain.Principal, error)
}

// APIKeyStore persists merchant API keys and their hashes.
type APIKeyStore interface {
	CreateAPIKey(ctx context.Context, key identitydomain.APIKey, secretHash []byte) error
	GetAPIKeyByID(ctx context.Context, keyID string) (identitydomain.APIKey, []byte, error)
	GetAPIKey(ctx context.Context, tenantID, keyID string) (identitydomain.APIKey, error)
	RevokeAPIKey(ctx context.Context, tenantID, keyID string, revokedAt time.Time) (bool, error)
	UpdateLastUsed(ctx context.Context, tenantID, keyID string, usedAt time.Time) error
	ListAPIKeys(ctx context.Context, tenantID string) ([]identitydomain.APIKey, error)
}

// MerchantDirectory checks that a merchant belongs to a tenant.
type MerchantDirectory interface {
	Exists(ctx context.Context, tenantID, merchantID string) (bool, error)
}

// AuditRecorder persists immutable audit records.
type AuditRecorder interface {
	Record(ctx context.Context, rec identitydomain.AuditRecord) error
}

// Authorizer checks role and scope permissions.
type Authorizer interface {
	Allow(p identitydomain.Principal, action string) error
}

// UnitOfWork runs a function inside a database transaction.
type UnitOfWork interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
	WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error
}

// Clock returns the current time.
type Clock interface {
	Now() time.Time
}

// IDGenerator creates opaque identifiers.
type IDGenerator interface {
	NewID(prefix string) string
}
