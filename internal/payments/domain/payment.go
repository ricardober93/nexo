package domain

import (
	"fmt"
	"time"
)

// PaymentIntent is the aggregate root of a payment.
type PaymentIntent struct {
	ID             string
	TenantID       string
	MerchantID     string
	Reference      string
	Amount         Money
	Status         PaymentStatus
	CapturedAmount Money
	RefundedAmount Money
	Version        int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NewPaymentIntent creates a payment in CREATED status with optimistic
// version 1 and UTC timestamps.
func NewPaymentIntent(id, tenantID, merchantID, reference string, amount Money, now time.Time) (PaymentIntent, error) {
	if id == "" || tenantID == "" || merchantID == "" {
		return PaymentIntent{}, fmt.Errorf("%w: id, tenant and merchant are required", ErrInvalidArgument)
	}
	if err := amount.validate(); err != nil {
		return PaymentIntent{}, err
	}
	if amount.MinorUnits <= 0 {
		return PaymentIntent{}, fmt.Errorf("%w: payment amount must be positive", ErrInvalidAmount)
	}
	zero, err := ZeroMoney(amount.Currency)
	if err != nil {
		return PaymentIntent{}, err
	}
	ts := now.UTC()
	return PaymentIntent{
		ID:             id,
		TenantID:       tenantID,
		MerchantID:     merchantID,
		Reference:      reference,
		Amount:         amount,
		Status:         PaymentCreated,
		CapturedAmount: zero,
		RefundedAmount: zero,
		Version:        1,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}, nil
}

// BeginAuthorization moves a CREATED payment to PROCESSING before the external
// call is made.
func (p *PaymentIntent) BeginAuthorization(attemptID string, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentCreated {
		return fmt.Errorf("%w: cannot authorize a payment in status %s", ErrInvalidTransition, p.Status)
	}
	p.Status = PaymentProcessing
	p.touch(now)
	return nil
}

// ApplyAuthorization applies the outcome of an authorization attempt to a
// PROCESSING payment.
func (p *PaymentIntent) ApplyAuthorization(attemptID string, result AttemptResult, now time.Time) error {
	if attemptID == "" {
		return fmt.Errorf("%w: attempt id is required", ErrInvalidArgument)
	}
	if p.Status != PaymentProcessing {
		return fmt.Errorf("%w: cannot apply an authorization result to a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if err := result.Validate(); err != nil {
		return err
	}
	switch result.Status {
	case AttemptSucceeded:
		p.Status = PaymentAuthorized
	case AttemptFailed:
		p.Status = PaymentFailed
	case AttemptUnknown:
		p.Status = PaymentUnknown
	default:
		return fmt.Errorf("%w: unknown attempt status %q", ErrInvalidAttemptResult, result.Status)
	}
	p.touch(now)
	return nil
}

// ApplyRefundSettled applies a settled refund to a captured payment. The
// refund flow that drives it arrives in the refunds-and-compensation change.
func (p *PaymentIntent) ApplyRefundSettled(amount Money, now time.Time) error {
	if p.Status != PaymentCaptured && p.Status != PaymentPartiallyRefunded {
		return fmt.Errorf("%w: cannot refund a payment in status %s", ErrInvalidTransition, p.Status)
	}
	if err := amount.validate(); err != nil {
		return err
	}
	if amount.MinorUnits <= 0 {
		return fmt.Errorf("%w: refund amount must be positive", ErrInvalidAmount)
	}
	if amount.Currency != p.CapturedAmount.Currency {
		return fmt.Errorf("%w: refund currency %s does not match captured currency %s", ErrCurrencyMismatch, amount.Currency, p.CapturedAmount.Currency)
	}
	refunded, err := p.RefundedAmount.Add(amount)
	if err != nil {
		return err
	}
	if refunded.MinorUnits > p.CapturedAmount.MinorUnits {
		return fmt.Errorf("%w: refund of %d exceeds remaining captured amount %d", ErrInsufficientAmount, amount.MinorUnits, p.CapturedAmount.MinorUnits-p.RefundedAmount.MinorUnits)
	}
	p.RefundedAmount = refunded
	if p.RefundedAmount.MinorUnits == p.CapturedAmount.MinorUnits {
		p.Status = PaymentRefunded
	} else {
		p.Status = PaymentPartiallyRefunded
	}
	p.touch(now)
	return nil
}

func (p *PaymentIntent) touch(now time.Time) {
	p.Version++
	p.UpdatedAt = now.UTC()
}
