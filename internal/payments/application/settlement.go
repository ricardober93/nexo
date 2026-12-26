package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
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
	ledger      LedgerPoster
	fees        CaptureFeeSchedule
	events      EventPublisher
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
		if attempt.Operation == domain.OperationCapture && payment.Status == domain.PaymentCaptured && result.Status == domain.AttemptSucceeded {
			if err := postCaptureLedger(ctx, deps, tenantID, payment, attempt); err != nil {
				return err
			}
		}
		if payment.Status != from {
			if err := publishPaymentEvent(ctx, deps, tenantID, payment, attempt, result); err != nil {
				return err
			}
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

// postCaptureLedger posts the balanced capture entry inside the current
// settlement transaction. Any error rolls back the payment transition too.
func postCaptureLedger(ctx context.Context, deps settlementDeps, tenantID string, payment domain.PaymentIntent, attempt domain.PaymentAttempt) error {
	if deps.ledger == nil || deps.fees == nil {
		return errors.New("capture ledger dependencies are not configured")
	}
	amount := ledgerdomain.Money{
		MinorUnits: payment.CapturedAmount.MinorUnits,
		Currency:   string(payment.CapturedAmount.Currency),
	}
	fee, err := deps.fees.CaptureFee(ctx, tenantID, attempt.ProviderID, amount)
	if err != nil {
		return fmt.Errorf("resolve capture fee: %w", err)
	}
	if _, err := deps.ledger.RecordCapture(ctx, ledgerapplication.RecordCaptureCommand{
		TenantID:           tenantID,
		PaymentID:          payment.ID,
		CaptureOperationID: attempt.ID,
		ProviderID:         attempt.ProviderID,
		MerchantID:         payment.MerchantID,
		Amount:             amount,
		Fee:                fee,
	}); err != nil {
		return fmt.Errorf("record capture ledger entry: %w", err)
	}
	return nil
}

func publishPaymentEvent(
	ctx context.Context,
	deps settlementDeps,
	tenantID string,
	payment domain.PaymentIntent,
	attempt domain.PaymentAttempt,
	result domain.AttemptResult,
) error {
	if deps.events == nil {
		return nil
	}
	var eventType string
	switch payment.Status {
	case domain.PaymentAuthorized:
		eventType = "payment.authorized.v1"
	case domain.PaymentCaptured:
		eventType = "payment.captured.v1"
	case domain.PaymentFailed:
		eventType = "payment.failed.v1"
	case domain.PaymentCanceled:
		eventType = "payment.canceled.v1"
	default:
		return nil
	}
	providerReference := result.ProviderReference
	if providerReference == "" {
		providerReference = attempt.ProviderReference
	}
	payload, err := json.Marshal(struct {
		PaymentID         string       `json:"payment_id"`
		MerchantID        string       `json:"merchant_id"`
		Status            string       `json:"status"`
		Amount            moneyPayload `json:"amount"`
		CapturedAmount    moneyPayload `json:"captured_amount"`
		ProviderID        string       `json:"provider_id"`
		ProviderReference string       `json:"provider_reference,omitempty"`
		Reference         string       `json:"reference,omitempty"`
	}{
		PaymentID:         payment.ID,
		MerchantID:        payment.MerchantID,
		Status:            string(payment.Status),
		Amount:            moneyPayload{MinorUnits: payment.Amount.MinorUnits, Currency: string(payment.Amount.Currency)},
		CapturedAmount:    moneyPayload{MinorUnits: payment.CapturedAmount.MinorUnits, Currency: string(payment.CapturedAmount.Currency)},
		ProviderID:        attempt.ProviderID,
		ProviderReference: providerReference,
		Reference:         payment.Reference,
	})
	if err != nil {
		return fmt.Errorf("encode payment event: %w", err)
	}
	return deps.events.Publish(ctx, Event{
		ID:            deps.ids.NewID("evt"),
		TenantID:      tenantID,
		AggregateType: "payment",
		AggregateID:   payment.ID,
		Type:          eventType,
		Version:       "v1",
		Payload:       payload,
		OccurredAt:    payment.UpdatedAt,
	})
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
