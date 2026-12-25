package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	ledgerdomain "github.com/ricardober93/nexo/internal/ledger/domain"
	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

// RefundPaymentCommand requests a partial or total refund over a captured
// payment. IdempotencyKey is mandatory.
type RefundPaymentCommand struct {
	TenantID       string
	PaymentID      string
	IdempotencyKey string
	Amount         domain.Money
	Reason         string
}

// RefundPayment reserves the refund amount atomically, calls the provider
// outside any transaction with a stable key derived from the refund id and
// settles the outcome in a second short transaction.
func (s *PaymentService) RefundPayment(ctx context.Context, cmd RefundPaymentCommand) (domain.Refund, error) {
	if err := validateIdempotencyKey(cmd.IdempotencyKey); err != nil {
		return domain.Refund{}, err
	}
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return domain.Refund{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	amount, err := domain.NewMoney(cmd.Amount.MinorUnits, string(cmd.Amount.Currency))
	if err != nil {
		return domain.Refund{}, err
	}
	hash, err := CanonicalPayloadHash(refundPayload{
		PaymentID: cmd.PaymentID,
		Amount:    moneyPayload{MinorUnits: amount.MinorUnits, Currency: string(amount.Currency)},
		Reason:    cmd.Reason,
	})
	if err != nil {
		return domain.Refund{}, err
	}

	now := s.clock.Now()
	refundID := s.ids.NewID("ref")
	var (
		reserved domain.Refund
		existing IdempotencyRecord
		found    bool
	)
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		leaseUntil := now.Add(s.idempotencyLease)
		existingRecord, created, err := s.idempotency.Reserve(ctx, IdempotencyRecord{
			TenantID:       cmd.TenantID,
			Operation:      OperationRefundPayment,
			Key:            cmd.IdempotencyKey,
			RequestHash:    hash,
			State:          IdempotencyInProgress,
			ResourceID:     refundID,
			CreatedAt:      now,
			ExpiresAt:      now.Add(s.idempotencyTTL),
			OwnerID:        s.ownerID,
			LeaseExpiresAt: &leaseUntil,
		})
		if err != nil {
			return err
		}
		if !created {
			existing = existingRecord
			found = true
			return nil
		}
		if _, err := s.payments.ReserveRefund(ctx, cmd.TenantID, cmd.PaymentID, amount, now); err != nil {
			return mapRefundConflict(err)
		}
		refund, err := domain.NewRefund(refundID, cmd.TenantID, cmd.PaymentID, s.defaultProviderID, amount, cmd.Reason, now)
		if err != nil {
			return err
		}
		if err := refund.BeginProcessing(now); err != nil {
			return err
		}
		if err := s.refunds.Create(ctx, refund); err != nil {
			return err
		}
		reserved = refund
		return nil
	})
	if err != nil {
		return domain.Refund{}, err
	}
	if found {
		return s.handleExistingRefundIdempotency(ctx, existing, hash)
	}

	result, callErr := s.gateway.Refund(ctx, providers.RefundRequest{
		ProviderID:     s.defaultProviderID,
		IdempotencyKey: providerRefundIdempotencyKey(reserved.ID),
		PaymentID:      reserved.PaymentID,
		RefundID:       reserved.ID,
		Amount: providers.Amount{
			MinorUnits: reserved.Amount.MinorUnits,
			Currency:   string(reserved.Amount.Currency),
		},
	})
	attemptResult := mapProviderResult(result, callErr)
	return s.settleRefund(ctx, cmd.TenantID, cmd.IdempotencyKey, reserved.ID, attemptResult)
}

// GetRefund returns a refund scoped to its tenant.
func (s *PaymentService) GetRefund(ctx context.Context, tenantID, refundID string) (domain.Refund, error) {
	if tenantID == "" || refundID == "" {
		return domain.Refund{}, fmt.Errorf("%w: tenant and refund are required", domain.ErrInvalidArgument)
	}
	var refund domain.Refund
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		refund, getErr = s.refunds.Get(ctx, tenantID, refundID)
		return getErr
	})
	if err != nil {
		return domain.Refund{}, err
	}
	return refund, nil
}

// ListRefunds returns a chronological page of refunds for a payment, scoped to
// the tenant.
func (s *PaymentService) ListRefunds(ctx context.Context, tenantID, paymentID, after string, limit int) (Page[domain.Refund], error) {
	if tenantID == "" || paymentID == "" {
		return Page[domain.Refund]{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	var cursor *RefundCursor
	if after != "" {
		decoded, err := decodeRefundCursor(after)
		if err != nil {
			return Page[domain.Refund]{}, err
		}
		cursor = &decoded
	}

	var refunds []domain.Refund
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		if _, err := s.payments.Get(ctx, tenantID, paymentID); err != nil {
			return err
		}
		var listErr error
		refunds, listErr = s.refunds.ListByPayment(ctx, tenantID, paymentID, cursor, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.Refund]{}, err
	}
	page := Page[domain.Refund]{Data: refunds}
	if len(refunds) > limit {
		page.Data = refunds[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeRefundCursor(RefundCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.Refund{}
	}
	return page, nil
}

func (s *PaymentService) handleExistingRefundIdempotency(ctx context.Context, rec IdempotencyRecord, hash [32]byte) (domain.Refund, error) {
	if rec.RequestHash != hash {
		return domain.Refund{}, ErrIdempotencyConflict
	}
	switch rec.State {
	case IdempotencyCompleted:
		return s.GetRefund(ctx, rec.TenantID, rec.ResourceID)
	case IdempotencyInProgress:
		until := s.clock.Now().Add(s.idempotencyWaitTimeout)
		waited, err := s.idempotency.WaitForCompletion(ctx, rec.TenantID, rec.Operation, rec.Key, until)
		if err != nil {
			return domain.Refund{}, err
		}
		if waited.RequestHash != hash {
			return domain.Refund{}, ErrIdempotencyConflict
		}
		return s.GetRefund(ctx, waited.TenantID, waited.ResourceID)
	default:
		return domain.Refund{}, fmt.Errorf("unknown idempotency state %q", rec.State)
	}
}

func (s *PaymentService) settleRefund(ctx context.Context, tenantID, idempotencyKey, refundID string, result domain.AttemptResult) (domain.Refund, error) {
	now := s.clock.Now()
	var settled domain.Refund
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		refund, err := s.refunds.GetForUpdate(ctx, tenantID, refundID)
		if err != nil {
			return err
		}
		if refund.Status.IsFinal() {
			settled = refund
			return nil
		}

		var (
			payment          domain.PaymentIntent
			expectedVersion  int64
			fromStatus       domain.PaymentStatus
			capturedAmount   domain.Money
			alreadyRefunded  domain.Money
			capturedFee      ledgerdomain.Money
			alreadyReversed  ledgerdomain.Money
			paymentWasLocked bool
		)
		if result.Status == domain.AttemptSucceeded {
			payment, err = s.payments.GetForUpdate(ctx, tenantID, refund.PaymentID)
			if err != nil {
				return err
			}
			expectedVersion = payment.Version
			fromStatus = payment.Status
			capturedAmount = payment.CapturedAmount
			alreadyRefunded = payment.RefundedAmount
			paymentWasLocked = true

			capturedMoney := ledgerdomain.Money{
				MinorUnits: capturedAmount.MinorUnits,
				Currency:   string(capturedAmount.Currency),
			}
			capturedFee, err = s.fees.CaptureFee(ctx, tenantID, refund.ProviderID, capturedMoney)
			if err != nil {
				return fmt.Errorf("resolve captured fee: %w", err)
			}
			alreadyReversed, err = s.alreadyReversedFee(ctx, tenantID, refund.PaymentID, capturedFee, capturedMoney)
			if err != nil {
				return err
			}
			if err := payment.SettleRefund(refund.ID, refund.Amount, now); err != nil {
				return mapRefundConflict(err)
			}
			if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
				return err
			}
		}

		if err := refund.ApplyResult(result, now); err != nil {
			return err
		}
		if err := s.refunds.Update(ctx, refund); err != nil {
			return err
		}

		switch result.Status {
		case domain.AttemptSucceeded:
			if _, err := s.ledger.RecordRefund(ctx, ledgerapplication.RecordRefundCommand{
				TenantID:              tenantID,
				PaymentID:             payment.ID,
				RefundID:              refund.ID,
				ProviderID:            refund.ProviderID,
				MerchantID:            payment.MerchantID,
				Amount:                ledgerdomain.Money{MinorUnits: refund.Amount.MinorUnits, Currency: string(refund.Amount.Currency)},
				CapturedAmount:        ledgerdomain.Money{MinorUnits: capturedAmount.MinorUnits, Currency: string(capturedAmount.Currency)},
				CapturedFee:           capturedFee,
				AlreadyRefundedAmount: ledgerdomain.Money{MinorUnits: alreadyRefunded.MinorUnits, Currency: string(alreadyRefunded.Currency)},
				AlreadyReversedFee:    alreadyReversed,
			}); err != nil {
				return fmt.Errorf("record refund ledger entry: %w", err)
			}
			if fromStatus != payment.Status {
				if err := s.history.Append(ctx, domain.StatusTransition{
					ID:         s.ids.NewID("his"),
					TenantID:   tenantID,
					PaymentID:  payment.ID,
					From:       fromStatus,
					To:         payment.Status,
					Reason:     "refund_settled",
					OccurredAt: payment.UpdatedAt,
				}); err != nil {
					return err
				}
			}
			if err := s.publishRefundEvent(ctx, tenantID, payment, refund); err != nil {
				return err
			}
		case domain.AttemptFailed:
			if !paymentWasLocked {
				payment, err = s.payments.GetForUpdate(ctx, tenantID, refund.PaymentID)
				if err != nil {
					return err
				}
				expectedVersion = payment.Version
			}
			if err := payment.ReleaseRefund(refund.ID, refund.Amount, now); err != nil {
				return mapRefundConflict(err)
			}
			if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
				return err
			}
		case domain.AttemptUnknown:
			// The reservation stays held until evidence resolves the refund.
		}

		response, err := s.presenter.Refunded(refund)
		if err != nil {
			return err
		}
		if err := s.idempotency.Complete(ctx, tenantID, OperationRefundPayment, idempotencyKey, response); err != nil {
			return err
		}
		settled = refund
		return nil
	})
	if err != nil {
		return domain.Refund{}, err
	}
	return settled, nil
}

func (s *PaymentService) alreadyReversedFee(ctx context.Context, tenantID, paymentID string, capturedFee, capturedAmount ledgerdomain.Money) (ledgerdomain.Money, error) {
	prior, err := s.refunds.ListSucceededByPayment(ctx, tenantID, paymentID)
	if err != nil {
		return ledgerdomain.Money{}, err
	}
	alreadyRefunded := ledgerdomain.Money{Currency: capturedAmount.Currency}
	alreadyReversed := ledgerdomain.Money{Currency: capturedAmount.Currency}
	for _, refund := range prior {
		refundMoney := ledgerdomain.Money{MinorUnits: refund.Amount.MinorUnits, Currency: string(refund.Amount.Currency)}
		reversal, err := ledgerapplication.RefundFeeReversal(capturedFee, capturedAmount, alreadyRefunded, alreadyReversed, refundMoney)
		if err != nil {
			return ledgerdomain.Money{}, fmt.Errorf("compute prior refund fee reversal: %w", err)
		}
		alreadyRefunded, err = alreadyRefunded.Add(refundMoney)
		if err != nil {
			return ledgerdomain.Money{}, err
		}
		alreadyReversed, err = alreadyReversed.Add(reversal)
		if err != nil {
			return ledgerdomain.Money{}, err
		}
	}
	return alreadyReversed, nil
}

func (s *PaymentService) publishRefundEvent(ctx context.Context, tenantID string, payment domain.PaymentIntent, refund domain.Refund) error {
	eventType := "payment.partially_refunded.v1"
	if payment.Status == domain.PaymentRefunded {
		eventType = "payment.refunded.v1"
	}
	payload, err := json.Marshal(struct {
		RefundID          string       `json:"refund_id"`
		PaymentID         string       `json:"payment_id"`
		Amount            moneyPayload `json:"amount"`
		Status            string       `json:"status"`
		ProviderReference string       `json:"provider_reference,omitempty"`
	}{
		RefundID:          refund.ID,
		PaymentID:         payment.ID,
		Amount:            moneyPayload{MinorUnits: refund.Amount.MinorUnits, Currency: string(refund.Amount.Currency)},
		Status:            string(payment.Status),
		ProviderReference: refund.ProviderReference,
	})
	if err != nil {
		return fmt.Errorf("encode refund event: %w", err)
	}
	return s.events.Publish(ctx, Event{
		ID:            s.ids.NewID(""),
		TenantID:      tenantID,
		AggregateType: "payment",
		AggregateID:   payment.ID,
		Type:          eventType,
		Version:       "v1",
		Payload:       payload,
		OccurredAt:    payment.UpdatedAt,
	})
}

func providerRefundIdempotencyKey(refundID string) string {
	return refundID
}

func mapRefundConflict(err error) error {
	if errors.Is(err, domain.ErrInvalidTransition) || errors.Is(err, domain.ErrInsufficientAmount) {
		return fmt.Errorf("%w: %w", ErrRefundConflict, err)
	}
	return err
}

func encodeRefundCursor(c RefundCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeRefundCursor(raw string) (RefundCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return RefundCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return RefundCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return RefundCursor{}, ErrInvalidCursor
	}
	return RefundCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
