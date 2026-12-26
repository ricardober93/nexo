// Package application implements the payment use cases and declares the ports
// they depend on. It must not import adapters or infrastructure packages.
package application

import (
	"context"
	"errors"
	"time"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/payments/domain"
)

// Port-level errors returned by repositories and services.
var (
	ErrPaymentNotFound    = errors.New("payment not found")
	ErrAttemptNotFound    = errors.New("attempt not found")
	ErrRefundNotFound     = errors.New("refund not found")
	ErrRefundConflict     = errors.New("refund conflict")
	ErrEvidenceConflict   = errors.New("evidence conflict")
	ErrNoEligibleProvider = errors.New("no eligible provider")
	ErrMerchantNotFound   = errors.New("merchant not found")
	ErrVersionConflict    = errors.New("version conflict")
	ErrInvalidCursor      = errors.New("invalid cursor")
	ErrRiskValidation     = errors.New("invalid risk request")
	ErrRiskReviewNotFound = errors.New("risk review not found")
	ErrRiskReviewConflict = errors.New("risk review conflict")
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

// RefundCursor is the keyset position for paginating refunds.
type RefundCursor struct {
	CreatedAt time.Time
	ID        string
}

// PaymentCursor is the keyset position for paginating payments, ordered by
// created_at DESC, id DESC.
type PaymentCursor struct {
	CreatedAt time.Time
	ID        string
}

// PaymentFilter narrows the payments returned by the list query.
type PaymentFilter struct {
	Status      string
	MerchantID  string
	CreatedFrom *time.Time
	CreatedTo   *time.Time
}

// PaymentRepository persists payment intents.
type PaymentRepository interface {
	Create(ctx context.Context, p domain.PaymentIntent) error
	Get(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error)
	GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentIntent, error)
	Update(ctx context.Context, p domain.PaymentIntent, expectedVersion int64) error
	ReserveRefund(ctx context.Context, tenantID, paymentID string, amount domain.Money, now time.Time) (domain.PaymentIntent, error)
	ConfirmedStats(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (count int64, amountMinor int64, err error)
	List(ctx context.Context, tenantID string, filter PaymentFilter, after *PaymentCursor, limit int) ([]domain.PaymentIntent, error)
}

// RefundRepository persists refunds.
type RefundRepository interface {
	Create(ctx context.Context, refund domain.Refund) error
	Get(ctx context.Context, tenantID, id string) (domain.Refund, error)
	GetForUpdate(ctx context.Context, tenantID, id string) (domain.Refund, error)
	Update(ctx context.Context, refund domain.Refund) error
	ListByPayment(ctx context.Context, tenantID, paymentID string, after *RefundCursor, limit int) ([]domain.Refund, error)
	ListSucceededByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Refund, error)
	// ListOpenRefunds is the worker query over PROCESSING and UNKNOWN refunds
	// across tenants.
	ListOpenRefunds(ctx context.Context, limit int) ([]domain.Refund, error)
}

// AttemptRepository persists provider attempts.
type AttemptRepository interface {
	Create(ctx context.Context, a domain.PaymentAttempt) error
	GetForUpdate(ctx context.Context, tenantID, id string) (domain.PaymentAttempt, error)
	Update(ctx context.Context, a domain.PaymentAttempt) error
	ListByPayment(ctx context.Context, tenantID, paymentID string, after *AttemptCursor, limit int) ([]domain.PaymentAttempt, error)
	LatestByPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentAttempt, error)
	// AuthorizationProvider returns the provider of the successful AUTHORIZE
	// attempt so later operations stay on the same provider.
	AuthorizationProvider(ctx context.Context, tenantID, paymentID string) (string, error)
}

// HistoryRepository appends immutable status transitions.
type HistoryRepository interface {
	Append(ctx context.Context, transition domain.StatusTransition) error
	ListByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.StatusTransition, error)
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

// LedgerPoster records confirmed captures and refunds in the double-entry
// ledger. It is invoked inside the transaction that confirms the financial
// event so the payment and its journal entry commit or roll back together.
type LedgerPoster interface {
	RecordCapture(ctx context.Context, cmd ledgerapplication.RecordCaptureCommand) (ledgerdomain.JournalEntry, error)
	RecordRefund(ctx context.Context, cmd ledgerapplication.RecordRefundCommand) (ledgerdomain.JournalEntry, error)
	PostedCaptureFee(ctx context.Context, tenantID, paymentID, currency string) (ledgerdomain.Money, error)
}

// RouteSelectionCommand requests a provider selection for an authorization.
type RouteSelectionCommand struct {
	TenantID           string
	PaymentID          string
	Operation          string
	Amount             domain.Money
	RequiredOperations []string
}

// RouteSelection is the selected provider and the deterministic ranking used
// for safe failover.
type RouteSelection struct {
	ProviderID string
	Ranked     []string
}

// RouteSelector selects a provider deterministically before an attempt is
// created.
type RouteSelector interface {
	SelectRoute(ctx context.Context, cmd RouteSelectionCommand) (RouteSelection, error)
}

// RiskExplanation describes one evaluated risk rule.
type RiskExplanation struct {
	RuleID   string
	RuleType string
	Reason   string
}

// RiskAssessment is the payments-facing view of a risk evaluation.
type RiskAssessment struct {
	Decision      string
	PolicyID      string
	PolicyVersion int
	Explanations  []RiskExplanation
}

// RiskEvaluationCommand requests a risk evaluation for an authorization.
type RiskEvaluationCommand struct {
	TenantID    string
	MerchantID  string
	PaymentID   string
	AmountMinor int64
	Currency    string
}

// RiskEvaluator evaluates and persists the risk decision before routing.
type RiskEvaluator interface {
	EvaluateRisk(ctx context.Context, cmd RiskEvaluationCommand) (RiskAssessment, error)
}

// RiskReader returns the latest risk assessment of a payment when present.
type RiskReader interface {
	LatestRisk(ctx context.Context, tenantID, paymentID string) (RiskAssessment, bool, error)
}

// RiskReviewCommand resolves an open manual risk review.
type RiskReviewCommand struct {
	TenantID  string
	PaymentID string
	Actor     string
	Decision  string
	Reason    string
}

// RiskReviewer resolves an open manual risk review.
type RiskReviewer interface {
	ReviewRisk(ctx context.Context, cmd RiskReviewCommand) error
}

// CaptureFeeSchedule resolves the platform fee of a capture for a tenant and
// provider.
type CaptureFeeSchedule interface {
	CaptureFee(ctx context.Context, tenantID, providerID string, amount ledgerdomain.Money) (ledgerdomain.Money, error)
}

// ReconciliationOperation is a neutral projection of an internal provider
// operation exposed to the reconciliation module.
type ReconciliationOperation struct {
	PaymentID         string
	ProviderID        string
	ProviderReference string
	IdempotencyKey    string
	Operation         string
	Status            string
	Currency          string
	AmountMinor       int64
}

// ReconciliationSource lists internal operations for reconciliation.
type ReconciliationSource interface {
	ListReconciliationOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]ReconciliationOperation, error)
}
