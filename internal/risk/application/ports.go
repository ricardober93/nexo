// Package application implements the risk use cases and declares the ports
// they depend on. It must not import adapters or infrastructure packages.
package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/risk/domain"
)

// Application-level errors returned by repositories and the service.
var (
	ErrPolicyNotFound   = errors.New("risk policy not found")
	ErrDecisionNotFound = errors.New("risk decision not found")
	ErrReviewNotFound   = errors.New("risk review not found")
	ErrReviewConflict   = errors.New("risk review conflict")
)

// PolicyRepository persists versioned risk policies.
type PolicyRepository interface {
	ActivePolicy(ctx context.Context, tenantID string) (domain.Policy, error)
	EnsureDefaultPolicy(ctx context.Context, tenantID string, policy domain.Policy) (domain.Policy, error)
}

// DecisionRecord is one persisted evaluation of a payment.
type DecisionRecord struct {
	ID            string
	TenantID      string
	PaymentID     string
	PolicyID      string
	PolicyVersion int
	Decision      domain.Decision
	Explanations  []domain.Explanation
	Input         domain.Input
	CreatedAt     time.Time
}

// DecisionRepository persists and reads risk evaluations.
type DecisionRepository interface {
	Save(ctx context.Context, record DecisionRecord) error
	LatestForPayment(ctx context.Context, tenantID, paymentID string) (DecisionRecord, error)
}

// ReviewRepository persists manual reviews of held payments.
type ReviewRepository interface {
	GetForPayment(ctx context.Context, tenantID, paymentID string) (domain.Review, error)
	Create(ctx context.Context, review domain.Review) error
	Resolve(ctx context.Context, tenantID, paymentID string, status domain.ReviewStatus, actor, reason string, resolvedAt time.Time) (domain.Review, error)
}

// HistoryQuery asks for confirmed payment history in the given windows at the
// evaluation instant.
type HistoryQuery struct {
	TenantID   string
	MerchantID string
	Currency   string
	At         time.Time
	Windows    []int
}

// HistorySource computes frequency and accumulated amount history from the
// payments module approved contract.
type HistorySource interface {
	History(ctx context.Context, query HistoryQuery) (domain.History, error)
}

// AuditRecorder persists immutable audit entries for manual resolutions.
type AuditRecorder interface {
	Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, metadata string) error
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
