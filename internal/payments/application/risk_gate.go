package application

import (
	"context"
	"errors"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// evaluateAuthorizationRisk runs the deterministic risk engine before any
// routing or provider call. It returns a non-nil result with the stored HTTP
// response when the authorization is DENY or REVIEW; ALLOW returns nil so the
// normal authorization path continues.
func (s *PaymentService) evaluateAuthorizationRisk(
	ctx context.Context,
	cmd AuthorizePaymentCommand,
	hash [32]byte,
	now time.Time,
) (*PaymentResult, error) {
	var (
		existing IdempotencyRecord
		replay   bool
	)
	if err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		record, err := s.idempotency.Get(ctx, cmd.TenantID, OperationAuthorizePayment, cmd.IdempotencyKey)
		if errors.Is(err, ErrIdempotencyRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		existing = record
		replay = true
		return nil
	}); err != nil {
		return nil, err
	}
	if replay {
		result, err := s.handleExistingIdempotency(ctx, existing, hash)
		if err != nil {
			return nil, err
		}
		return &result, nil
	}

	var (
		payment    domain.PaymentIntent
		evaluate   bool
		assessment RiskAssessment
	)
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		current, err := s.payments.Get(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		payment = current
		if current.Status != domain.PaymentCreated {
			return nil
		}
		evaluate = true
		assessment, err = s.risk.EvaluateRisk(ctx, RiskEvaluationCommand{
			TenantID:    cmd.TenantID,
			MerchantID:  current.MerchantID,
			PaymentID:   current.ID,
			AmountMinor: current.Amount.MinorUnits,
			Currency:    string(current.Amount.Currency),
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if !evaluate {
		return nil, nil
	}

	var response StoredResponse
	switch assessment.Decision {
	case string(domainRiskDecisionDeny):
		response, err = s.presenter.RiskDenied(payment, assessment)
	case string(domainRiskDecisionReview):
		response, err = s.presenter.RiskHeld(payment, assessment)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var (
		recordExisting IdempotencyRecord
		found          bool
	)
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		leaseUntil := now.Add(s.idempotencyLease)
		record, created, err := s.idempotency.Reserve(ctx, IdempotencyRecord{
			TenantID:       cmd.TenantID,
			Operation:      OperationAuthorizePayment,
			Key:            cmd.IdempotencyKey,
			RequestHash:    hash,
			State:          IdempotencyInProgress,
			ResourceID:     payment.ID,
			CreatedAt:      now,
			ExpiresAt:      now.Add(s.idempotencyTTL),
			OwnerID:        s.ownerID,
			LeaseExpiresAt: &leaseUntil,
		})
		if err != nil {
			return err
		}
		if !created {
			recordExisting = record
			found = true
			return nil
		}
		return s.idempotency.Complete(ctx, cmd.TenantID, OperationAuthorizePayment, cmd.IdempotencyKey, response)
	})
	if err != nil {
		return nil, err
	}
	if found {
		result, err := s.handleExistingIdempotency(ctx, recordExisting, hash)
		if err != nil {
			return nil, err
		}
		return &result, nil
	}
	return &PaymentResult{Replay: &response, ResourceID: payment.ID}, nil
}

// Local aliases keep the gate independent from the risk module's domain types.
type riskDecision string

const (
	domainRiskDecisionDeny   riskDecision = "DENY"
	domainRiskDecisionReview riskDecision = "REVIEW"
)
