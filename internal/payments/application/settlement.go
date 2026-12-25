package application

import (
	"context"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// attemptCompletion optionally stores the idempotent response snapshot in the
// same transaction that settles an attempt.
type attemptCompletion struct {
	tenantID  string
	operation string
	key       string
	presenter func(domain.PaymentIntent) (StoredResponse, error)
}

type settlementDeps struct {
	payments    PaymentRepository
	attempts    AttemptRepository
	history     HistoryRepository
	providerOps ProviderOperationRepository
	idempotency IdempotencyStore
	uow         UnitOfWork
	ids         IDGenerator
}

// settleAttempt records the provider outcome of an attempt and the resulting
// payment transition in a single short transaction. The provider operation
// record is finished in the same transaction, so a crash before commit leaves
// the operation PENDING for recovery.
func settleAttemptTx(
	ctx context.Context,
	deps settlementDeps,
	now time.Time,
	tenantID, paymentID, attemptID, reasonPrefix string,
	result domain.AttemptResult,
	apply func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error,
	completion *attemptCompletion,
) (domain.PaymentIntent, error) {
	var settled domain.PaymentIntent
	err := deps.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		payment, err := deps.payments.GetForUpdate(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		expectedVersion := payment.Version
		from := payment.Status
		if err := apply(&payment, result, now); err != nil {
			return err
		}
		if err := deps.payments.Update(ctx, payment, expectedVersion); err != nil {
			return err
		}

		attempt, err := deps.attempts.GetForUpdate(ctx, tenantID, attemptID)
		if err != nil {
			return err
		}
		if err := attempt.ApplyResult(result, now); err != nil {
			return err
		}
		if err := deps.attempts.Update(ctx, attempt); err != nil {
			return err
		}

		opState, providerReference, errorClass := providerOperationOutcome(result)
		if err := deps.providerOps.FinishByAttempt(ctx, tenantID, attemptID, opState, providerReference, errorClass, now); err != nil {
			return err
		}

		if err := deps.history.Append(ctx, domain.StatusTransition{
			ID:         deps.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			AttemptID:  attemptID,
			From:       from,
			To:         payment.Status,
			Reason:     reasonPrefix + "_" + strings.ToLower(string(result.Status)),
			OccurredAt: payment.UpdatedAt,
		}); err != nil {
			return err
		}
		if completion != nil {
			response, err := completion.presenter(payment)
			if err != nil {
				return err
			}
			if err := deps.idempotency.Complete(ctx, completion.tenantID, completion.operation, completion.key, response); err != nil {
				return err
			}
		}
		settled = payment
		return nil
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	return settled, nil
}

func applyAttemptResult(op domain.AttemptOperation, attemptID string) func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
	switch op {
	case domain.OperationAuthorize:
		return func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyAuthorization(attemptID, r, now)
		}
	case domain.OperationCapture:
		return func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyCapture(attemptID, r, now)
		}
	case domain.OperationCancel:
		return func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyCancel(attemptID, r, now)
		}
	default:
		return nil
	}
}
