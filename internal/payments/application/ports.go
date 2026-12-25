// Package application implements the payment use cases and declares the ports
// they depend on. It must not import adapters or infrastructure packages.
package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// Port-level errors returned by repositories and services.
var (
	ErrPaymentNotFound  = errors.New("payment not found")
	ErrAttemptNotFound  = errors.New("attempt not found")
	ErrMerchantNotFound = errors.New("merchant not found")
	ErrVersionConflict  = errors.New("version conflict")
	ErrInvalidCursor    = errors.New("invalid cursor")
)

// Page is a cursor-paginated result.
type Page[T any] struct {
	Data       []T
	NextCursor string
}

// AttemptCursor is the keyset position for paginating attempts.
type AttemptCursor struct {
	CreatedAt time.Time
	ID        string
}

// PaymentRepository persists payment intents.
type PaymentRepository interface {
	Create(ctx context.Context, p domain.PaymentIntent) error
	Get(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error)
	GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error)
	Update(ctx context.Context, p domain.PaymentIntent, expectedVersion int64) error
}

// AttemptRepository persists provider attempts.
type AttemptRepository interface {
	Create(ctx context.Context, a domain.PaymentAttempt) error
	GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentAttempt, error)
	Update(ctx context.Context, a domain.PaymentAttempt) error
	ListByPayment(ctx context.Context, tenantID, paymentID string, after *AttemptCursor, limit int) ([]domain.PaymentAttempt, error)
}

// HistoryRepository appends immutable status transitions.
type HistoryRepository interface {
	Append(ctx context.Context, transition domain.StatusTransition) error
}

// MerchantDirectory checks that a merchant belongs to a tenant.
type MerchantDirectory interface {
	Exists(ctx context.Context, tenantID, merchantID string) (bool, error)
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
