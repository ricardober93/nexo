package domain

import (
	"fmt"
	"time"
)

// RefundStatus is the lifecycle state of a refund.
type RefundStatus string

const (
	RefundPending    RefundStatus = "PENDING"
	RefundProcessing RefundStatus = "PROCESSING"
	RefundSucceeded  RefundStatus = "SUCCEEDED"
	RefundFailed     RefundStatus = "FAILED"
	RefundUnknown    RefundStatus = "UNKNOWN"
)

// IsValid reports whether the refund status is known.
func (s RefundStatus) IsValid() bool {
	switch s {
	case RefundPending, RefundProcessing, RefundSucceeded, RefundFailed, RefundUnknown:
		return true
	default:
		return false
	}
}

// IsFinal reports whether the refund reached a definitive state.
func (s RefundStatus) IsFinal() bool {
	return s == RefundSucceeded || s == RefundFailed
}

// HoldsReservation reports whether the refund still reserves its amount.
func (s RefundStatus) HoldsReservation() bool {
	return s == RefundPending || s == RefundProcessing || s == RefundUnknown
}

// Refund is a partial or total refund requested over a captured payment.
type Refund struct {
	ID                string
	TenantID          string
	PaymentID         string
	ProviderID        string
	Amount            Money
	ReservedAmount    Money
	Status            RefundStatus
	ProviderReference string
	FailureClass      FailureClass
	Reason            string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// NewRefund creates a PENDING refund whose full amount is reserved.
func NewRefund(id, tenantID, paymentID, providerID string, amount Money, reason string, now time.Time) (Refund, error) {
	if id == "" || tenantID == "" || paymentID == "" || providerID == "" {
		return Refund{}, fmt.Errorf("%w: refund id, tenant, payment and provider are required", ErrInvalidArgument)
	}
	if err := amount.validate(); err != nil {
		return Refund{}, err
	}
	if amount.MinorUnits <= 0 {
		return Refund{}, fmt.Errorf("%w: refund amount must be positive", ErrInvalidAmount)
	}
	ts := now.UTC()
	return Refund{
		ID:             id,
		TenantID:       tenantID,
		PaymentID:      paymentID,
		ProviderID:     providerID,
		Amount:         amount,
		ReservedAmount: amount,
		Status:         RefundPending,
		Reason:         reason,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}, nil
}

// BeginProcessing moves a PENDING refund to PROCESSING before the provider call.
func (r *Refund) BeginProcessing(now time.Time) error {
	if r.Status != RefundPending {
		return fmt.Errorf("%w: cannot start processing a refund in status %s", ErrInvalidTransition, r.Status)
	}
	r.Status = RefundProcessing
	r.UpdatedAt = now.UTC()
	return nil
}

// ApplyResult records the provider outcome of a PENDING, PROCESSING or UNKNOWN
// refund. A definitive result releases the reservation; UNKNOWN keeps it.
func (r *Refund) ApplyResult(result AttemptResult, now time.Time) error {
	if r.Status != RefundPending && r.Status != RefundProcessing && r.Status != RefundUnknown {
		return fmt.Errorf("%w: cannot apply a result to a refund in status %s", ErrInvalidTransition, r.Status)
	}
	if err := result.Validate(); err != nil {
		return err
	}
	switch result.Status {
	case AttemptSucceeded:
		r.Status = RefundSucceeded
		r.ReservedAmount = Money{MinorUnits: 0, Currency: r.Amount.Currency}
	case AttemptFailed:
		r.Status = RefundFailed
		r.ReservedAmount = Money{MinorUnits: 0, Currency: r.Amount.Currency}
	case AttemptUnknown:
		r.Status = RefundUnknown
		r.ReservedAmount = r.Amount
	default:
		return fmt.Errorf("%w: unknown attempt status %q", ErrInvalidAttemptResult, result.Status)
	}
	r.ProviderReference = result.ProviderReference
	r.FailureClass = result.FailureClass
	r.UpdatedAt = now.UTC()
	return nil
}
