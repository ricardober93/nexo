// Package application implements routing use cases and declares ports.
package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/routing/domain"
)

var (
	ErrPolicyNotFound      = errors.New("routing policy not found")
	ErrPolicyConflict      = errors.New("routing policy conflict")
	ErrDecisionNotFound    = errors.New("routing decision not found")
	ErrNoEligibleProviders = errors.New("no eligible providers")
)

// PolicyRepository persists routing policies.
type PolicyRepository interface {
	ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error)
	GetPolicy(ctx context.Context, tenantID, policyID string) (domain.Policy, error)
	ListPolicies(ctx context.Context, tenantID, status string) ([]domain.Policy, error)
	CreatePolicy(ctx context.Context, policy domain.Policy) error
	// EnsureDefaultPolicy inserts the default policy if absent and returns the
	// tenant's active policy, tolerating concurrent first-use creation.
	EnsureDefaultPolicy(ctx context.Context, tenantID string, policy domain.Policy) (domain.Policy, error)
	UpdatePolicy(ctx context.Context, policy domain.Policy) error
	ArchiveActive(ctx context.Context, tenantID string, now time.Time) error
	NextVersion(ctx context.Context, tenantID string) (int, error)
}

// DecisionRepository persists routing decisions.
type DecisionRepository interface {
	Save(ctx context.Context, tenantID, paymentID string, decision domain.Decision, now time.Time) error
	LatestForPayment(ctx context.Context, tenantID, paymentID string) (domain.Decision, error)
}

// HealthSource supplies the provider snapshot for routing.
type HealthSource interface {
	Snapshot(ctx context.Context, tenantID string, providerIDs []string) ([]domain.Candidate, error)
}

// UnitOfWork runs a tenant-scoped transaction.
type UnitOfWork interface {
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
