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

// refundPostReservationTimeout bounds the provider call and settlement that
// happen after a refund reservation is committed.
const refundPostReservationTimeout = 30 * time.Second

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
		reserved   domain.Refund
		existing   IdempotencyRecord
		found      bool
		providerID string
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
		authorizedProvider, err := s.attempts.AuthorizationProvider(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		providerID = authorizedProvider
		refund, err := domain.NewRefund(refundID, cmd.TenantID, cmd.PaymentID, providerID, amount, cmd.Reason, now)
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

	// Once the reservation is committed, the provider call and settlement must
	// not be aborted by a client disconnect: the refund is already visible as
	// PROCESSING and recovery resolves it if this process dies. A bounded
	// context detached from the caller cancellation keeps the request alive
	// long enough to settle.
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refundPostReservationTimeout)
	defer cancel()
	result, callErr := s.gateway.Refund(settleCtx, providers.RefundRequest{
		ProviderID:     providerID,
		IdempotencyKey: providerRefundIdempotencyKey(reserved.ID),
		PaymentID:      reserved.PaymentID,
		RefundID:       reserved.ID,
		Amount: providers.Amount{
			MinorUnits: reserved.Amount.MinorUnits,
			Currency:   string(reserved.Amount.Currency),
		},
	})
	attemptResult := mapProviderResult(result, callErr)
	return s.settleRefund(settleCtx, cmd.TenantID, cmd.IdempotencyKey, reserved.ID, attemptResult)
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

// ResolveRefundCommand applies external evidence to an UNKNOWN refund.
type ResolveRefundCommand struct {
	TenantID          string
	RefundID          string
	ProviderReference string
	Outcome           string // SETTLED or FAILED
}

// ResolvePaymentCommand mirrors the reconciliation PaymentResolver contract.
// For refund evidence (Outcome REFUND_SETTLED or REFUND_FAILED), RefundID is
// optional; when empty, ProviderReference carries the refund id (which is also
// the stable provider idempotency key).
type ResolvePaymentCommand struct {
	TenantID          string
	PaymentID         string
	ProviderReference string
	Operation         string
	Outcome           string
	RefundID          string
}

// PaymentResolver is the reconciliation-facing contract for resolving
// uncertain operations from external evidence. PaymentService implements the
// refund outcomes (REFUND_SETTLED and REFUND_FAILED).
type PaymentResolver interface {
	ResolveFromEvidence(ctx context.Context, cmd ResolvePaymentCommand) error
}

type refundDeps struct {
	payments PaymentRepository
	refunds  RefundRepository
	history  HistoryRepository
	ledger   LedgerPoster
	events   EventPublisher
	uow      UnitOfWork
	clock    Clock
	ids      IDGenerator
}

func (s *PaymentService) refundDeps() refundDeps {
	return refundDeps{
		payments: s.payments,
		refunds:  s.refunds,
		history:  s.history,
		ledger:   s.ledger,
		events:   s.events,
		uow:      s.uow,
		clock:    s.clock,
		ids:      s.ids,
	}
}

// ResolveRefundFromEvidence settles or releases a PROCESSING or UNKNOWN refund
// from external evidence. Processing the same evidence twice is a no-op.
func (s *PaymentService) ResolveRefundFromEvidence(ctx context.Context, cmd ResolveRefundCommand) error {
	return s.refundDeps().resolveFromEvidence(ctx, cmd)
}

// ResolveFromEvidence connects payment and refund resolution with the
// reconciliation PaymentResolver contract. Outcomes AUTHORIZED, CAPTURED and
// FAILED resolve an UNKNOWN payment; REFUND_SETTLED and REFUND_FAILED resolve
// an open refund.
func (s *PaymentService) ResolveFromEvidence(ctx context.Context, cmd ResolvePaymentCommand) error {
	outcome := strings.ToUpper(strings.TrimSpace(cmd.Outcome))
	switch outcome {
	case "AUTHORIZED", "CAPTURED", "FAILED":
		return s.resolvePaymentFromEvidence(ctx, cmd)
	case "REFUND_SETTLED", "REFUND_FAILED":
	default:
		return fmt.Errorf("%w: unsupported evidence outcome %q", domain.ErrInvalidArgument, cmd.Outcome)
	}
	if operation := strings.ToUpper(strings.TrimSpace(cmd.Operation)); operation != "" && operation != "REFUND" {
		return fmt.Errorf("%w: unsupported evidence operation %q", domain.ErrInvalidArgument, cmd.Operation)
	}
	refundID := cmd.RefundID
	providerReference := cmd.ProviderReference
	if refundID == "" {
		refundID = cmd.ProviderReference
		providerReference = cmd.ProviderReference
	}
	refundOutcome := "SETTLED"
	if outcome == "REFUND_FAILED" {
		refundOutcome = "FAILED"
	}
	return s.ResolveRefundFromEvidence(ctx, ResolveRefundCommand{
		TenantID:          cmd.TenantID,
		RefundID:          refundID,
		ProviderReference: providerReference,
		Outcome:           refundOutcome,
	})
}

func (d refundDeps) resolveFromEvidence(ctx context.Context, cmd ResolveRefundCommand) error {
	if cmd.TenantID == "" || cmd.RefundID == "" {
		return fmt.Errorf("%w: tenant and refund are required", domain.ErrInvalidArgument)
	}
	outcome := strings.ToUpper(strings.TrimSpace(cmd.Outcome))
	if outcome != "SETTLED" && outcome != "FAILED" {
		return fmt.Errorf("%w: unsupported refund evidence outcome %q", domain.ErrInvalidArgument, cmd.Outcome)
	}
	now := d.clock.Now()
	return d.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		refund, err := d.refunds.GetForUpdate(ctx, cmd.TenantID, cmd.RefundID)
		if err != nil {
			return err
		}
		want := domain.RefundSucceeded
		if outcome == "FAILED" {
			want = domain.RefundFailed
		}
		if refund.Status.IsFinal() {
			if refund.Status == want {
				return nil
			}
			return fmt.Errorf("%w: refund is already %s", ErrRefundConflict, refund.Status)
		}
		if refund.Status != domain.RefundUnknown && refund.Status != domain.RefundProcessing {
			return fmt.Errorf("%w: cannot resolve a refund in status %s from evidence", ErrRefundConflict, refund.Status)
		}

		var result domain.AttemptResult
		if want == domain.RefundSucceeded {
			providerReference := strings.TrimSpace(cmd.ProviderReference)
			if providerReference == "" {
				providerReference = refund.ProviderReference
			}
			if providerReference == "" {
				return fmt.Errorf("%w: provider reference is required for settled evidence", domain.ErrInvalidArgument)
			}
			result = domain.AttemptResult{Status: domain.AttemptSucceeded, ProviderReference: providerReference}
		} else {
			failureClass := refund.FailureClass
			if !failureClass.IsValid() || failureClass == domain.FailureUnknownOutcome {
				failureClass = domain.FailureDeclined
			}
			result = domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: failureClass}
		}
		_, err = d.applyResult(ctx, cmd.TenantID, refund, result, now)
		return err
	})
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
			response, err := s.presenter.Refunded(refund)
			if err != nil {
				return err
			}
			if err := s.idempotency.Complete(ctx, tenantID, OperationRefundPayment, idempotencyKey, response); err != nil {
				return err
			}
			settled = refund
			return nil
		}
		settledRefund, err := s.refundDeps().applyResult(ctx, tenantID, refund, result, now)
		if err != nil {
			return err
		}
		response, err := s.presenter.Refunded(settledRefund)
		if err != nil {
			return err
		}
		if err := s.idempotency.Complete(ctx, tenantID, OperationRefundPayment, idempotencyKey, response); err != nil {
			return err
		}
		settled = settledRefund
		return nil
	})
	if err != nil {
		return domain.Refund{}, err
	}
	return settled, nil
}

func (d refundDeps) applyResult(ctx context.Context, tenantID string, refund domain.Refund, result domain.AttemptResult, now time.Time) (domain.Refund, error) {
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
		var err error
		payment, err = d.payments.GetForUpdate(ctx, tenantID, refund.PaymentID)
		if err != nil {
			return domain.Refund{}, err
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
		// Use the fee actually posted in the capture entry, not the current
		// fee configuration, so fee config changes cannot skew reversals.
		capturedFee, err = d.ledger.PostedCaptureFee(ctx, tenantID, refund.PaymentID, string(capturedAmount.Currency))
		if err != nil {
			return domain.Refund{}, fmt.Errorf("resolve posted capture fee: %w", err)
		}
		alreadyReversed, err = d.alreadyReversedFee(ctx, tenantID, refund.PaymentID, capturedFee, capturedMoney)
		if err != nil {
			return domain.Refund{}, err
		}
		if err := payment.SettleRefund(refund.ID, refund.Amount, now); err != nil {
			return domain.Refund{}, mapRefundConflict(err)
		}
		if err := d.payments.Update(ctx, payment, expectedVersion); err != nil {
			return domain.Refund{}, err
		}
	}

	if err := refund.ApplyResult(result, now); err != nil {
		return domain.Refund{}, err
	}
	if err := d.refunds.Update(ctx, refund); err != nil {
		return domain.Refund{}, err
	}

	switch result.Status {
	case domain.AttemptSucceeded:
		if _, err := d.ledger.RecordRefund(ctx, ledgerapplication.RecordRefundCommand{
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
			return domain.Refund{}, fmt.Errorf("record refund ledger entry: %w", err)
		}
		if fromStatus != payment.Status {
			if err := d.history.Append(ctx, domain.StatusTransition{
				ID:         d.ids.NewID("his"),
				TenantID:   tenantID,
				PaymentID:  payment.ID,
				From:       fromStatus,
				To:         payment.Status,
				Reason:     "refund_settled",
				OccurredAt: payment.UpdatedAt,
			}); err != nil {
				return domain.Refund{}, err
			}
		}
		if err := d.publishRefundEvent(ctx, tenantID, payment, refund); err != nil {
			return domain.Refund{}, err
		}
	case domain.AttemptFailed:
		if !paymentWasLocked {
			var err error
			payment, err = d.payments.GetForUpdate(ctx, tenantID, refund.PaymentID)
			if err != nil {
				return domain.Refund{}, err
			}
			expectedVersion = payment.Version
		}
		if err := payment.ReleaseRefund(refund.ID, refund.Amount, now); err != nil {
			return domain.Refund{}, mapRefundConflict(err)
		}
		if err := d.payments.Update(ctx, payment, expectedVersion); err != nil {
			return domain.Refund{}, err
		}
	case domain.AttemptUnknown:
		// The reservation stays held until evidence resolves the refund.
	}
	return refund, nil
}

func (d refundDeps) alreadyReversedFee(ctx context.Context, tenantID, paymentID string, capturedFee, capturedAmount ledgerdomain.Money) (ledgerdomain.Money, error) {
	prior, err := d.refunds.ListSucceededByPayment(ctx, tenantID, paymentID)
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

func (d refundDeps) publishRefundEvent(ctx context.Context, tenantID string, payment domain.PaymentIntent, refund domain.Refund) error {
	eventType := "payment.partially_refunded.v1"
	if payment.Status == domain.PaymentRefunded {
		eventType = "payment.refunded.v1"
	}
	payload, err := json.Marshal(struct {
		RefundID          string       `json:"refund_id"`
		PaymentID         string       `json:"payment_id"`
		MerchantID        string       `json:"merchant_id"`
		Amount            moneyPayload `json:"amount"`
		Status            string       `json:"status"`
		ProviderReference string       `json:"provider_reference,omitempty"`
	}{
		RefundID:          refund.ID,
		PaymentID:         payment.ID,
		MerchantID:        payment.MerchantID,
		Amount:            moneyPayload{MinorUnits: refund.Amount.MinorUnits, Currency: string(refund.Amount.Currency)},
		Status:            string(payment.Status),
		ProviderReference: refund.ProviderReference,
	})
	if err != nil {
		return fmt.Errorf("encode refund event: %w", err)
	}
	return d.events.Publish(ctx, Event{
		ID:            d.ids.NewID(""),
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

var _ PaymentResolver = (*PaymentService)(nil)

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
