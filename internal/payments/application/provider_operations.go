package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// ProviderOperationState is the lifecycle state of one external call.
type ProviderOperationState string

const (
	ProviderOperationPending   ProviderOperationState = "PENDING"
	ProviderOperationSucceeded ProviderOperationState = "SUCCEEDED"
	ProviderOperationFailed    ProviderOperationState = "FAILED"
	ProviderOperationUnknown   ProviderOperationState = "UNKNOWN"
)

// ErrProviderOperationNotFound is returned when an attempt has no recorded
// provider operation.
var ErrProviderOperationNotFound = errors.New("provider operation not found")

// ProviderOperation records one external call with the stable idempotency key
// sent to the provider, so recovery can query the provider with the same key
// instead of issuing a new charge.
type ProviderOperation struct {
	ID                string
	TenantID          string
	PaymentID         string
	AttemptID         string
	ProviderID        string
	Type              domain.AttemptOperation
	IdempotencyKey    string
	RequestHash       [32]byte
	State             ProviderOperationState
	ProviderReference string
	ErrorClass        string
	StartedAt         time.Time
	FinishedAt        *time.Time
}

// ProviderOperationRepository persists provider operation records.
type ProviderOperationRepository interface {
	Create(ctx context.Context, op ProviderOperation) error
	FinishByAttempt(ctx context.Context, tenantID, attemptID string, state ProviderOperationState, providerReference, errorClass string, finishedAt time.Time) error
	GetByAttempt(ctx context.Context, tenantID, attemptID string) (ProviderOperation, error)
	ListByPayment(ctx context.Context, tenantID, paymentID string) ([]ProviderOperation, error)
}

// providerIdempotencyKey derives the stable key sent to the provider for an
// attempt. Retries and status queries reuse the value stored with the
// provider operation instead of generating a new key.
func providerIdempotencyKey(attemptID string) string {
	return attemptID
}

type providerAuthorizePayload struct {
	ProviderID string       `json:"provider_id"`
	PaymentID  string       `json:"payment_id"`
	Reference  string       `json:"reference"`
	Amount     moneyPayload `json:"amount"`
}

type providerCapturePayload struct {
	ProviderID string       `json:"provider_id"`
	PaymentID  string       `json:"payment_id"`
	Amount     moneyPayload `json:"amount"`
}

type providerCancelPayload struct {
	ProviderID string `json:"provider_id"`
	PaymentID  string `json:"payment_id"`
}

func providerOperationOutcome(r domain.AttemptResult) (ProviderOperationState, string, string) {
	switch r.Status {
	case domain.AttemptSucceeded:
		return ProviderOperationSucceeded, r.ProviderReference, ""
	case domain.AttemptFailed:
		return ProviderOperationFailed, "", string(r.FailureClass)
	default:
		errorClass := string(r.FailureClass)
		if errorClass == "" {
			errorClass = string(domain.FailureUnknownOutcome)
		}
		return ProviderOperationUnknown, r.ProviderReference, errorClass
	}
}
