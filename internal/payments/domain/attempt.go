package domain

import (
	"fmt"
	"time"
)

// AttemptResult is the classified outcome of an external operation.
type AttemptResult struct {
	Status            AttemptStatus
	ProviderReference string
	FailureClass      FailureClass
}

// Validate checks that the result is coherent with its status.
func (r AttemptResult) Validate() error {
	switch r.Status {
	case AttemptSucceeded:
		if r.ProviderReference == "" {
			return fmt.Errorf("%w: a successful attempt requires a provider reference", ErrInvalidAttemptResult)
		}
	case AttemptFailed:
		if !r.FailureClass.IsValid() || r.FailureClass == FailureUnknownOutcome {
			return fmt.Errorf("%w: a failed attempt requires a definitive failure class", ErrInvalidAttemptResult)
		}
	case AttemptUnknown:
		if r.FailureClass != "" && r.FailureClass != FailureUnknownOutcome {
			return fmt.Errorf("%w: an unknown attempt only accepts the %s failure class", ErrInvalidAttemptResult, FailureUnknownOutcome)
		}
	default:
		return fmt.Errorf("%w: unsupported status %q", ErrInvalidAttemptResult, r.Status)
	}
	return nil
}

// PaymentAttempt is one external operation tried for a payment with a
// specific provider.
type PaymentAttempt struct {
	ID                string
	PaymentID         string
	TenantID          string
	ProviderID        string
	Operation         AttemptOperation
	Status            AttemptStatus
	ProviderReference string
	FailureClass      FailureClass
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// NewPaymentAttempt creates a PENDING attempt.
func NewPaymentAttempt(id, tenantID, paymentID, providerID string, operation AttemptOperation, now time.Time) (PaymentAttempt, error) {
	if id == "" || tenantID == "" || paymentID == "" || providerID == "" {
		return PaymentAttempt{}, fmt.Errorf("%w: attempt id, tenant, payment and provider are required", ErrInvalidArgument)
	}
	if !operation.IsValid() {
		return PaymentAttempt{}, fmt.Errorf("%w: unsupported operation %q", ErrInvalidArgument, operation)
	}
	ts := now.UTC()
	return PaymentAttempt{
		ID:         id,
		TenantID:   tenantID,
		PaymentID:  paymentID,
		ProviderID: providerID,
		Operation:  operation,
		Status:     AttemptPending,
		CreatedAt:  ts,
		UpdatedAt:  ts,
	}, nil
}

// ApplyResult records the outcome of a PENDING or UNKNOWN attempt. UNKNOWN
// attempts are resolved when external evidence confirms the outcome.
func (a *PaymentAttempt) ApplyResult(result AttemptResult, now time.Time) error {
	if a.Status != AttemptPending && a.Status != AttemptUnknown {
		return fmt.Errorf("%w: attempt %s is already in status %s", ErrInvalidTransition, a.ID, a.Status)
	}
	if err := result.Validate(); err != nil {
		return err
	}
	a.Status = result.Status
	a.ProviderReference = result.ProviderReference
	a.FailureClass = result.FailureClass
	a.UpdatedAt = now.UTC()
	return nil
}
