package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

const (
	defaultRecoveryBatchSize  = 50
	defaultRecoveryRetryDelay = 5 * time.Second
)

// RecoveryDependencies groups the collaborators of RecoveryService.
type RecoveryDependencies struct {
	Idempotency        IdempotencyStore
	ProviderOperations ProviderOperationRepository
	Payments           PaymentRepository
	Attempts           AttemptRepository
	History            HistoryRepository
	Refunds            RefundRepository
	Events             EventPublisher
	Gateway            providers.Gateway
	UnitOfWork         UnitOfWork
	Clock              Clock
	IDs                IDGenerator
	Presenter          PaymentPresenter
	Ledger             LedgerPoster
	Fees               CaptureFeeSchedule
	OwnerID            string
	LeaseTTL           time.Duration
	RetryDelay         time.Duration
	Metrics            *IdempotencyMetrics
}

// RecoveryReport summarizes one recovery run.
type RecoveryReport struct {
	Scanned      int
	Completed    int
	Resolved     int
	Retried      int
	StillUnknown int
}

// RecoveryService recovers idempotency keys whose owner disappeared or whose
// lease expired, resolving them from provider evidence before retrying.
type RecoveryService struct {
	idempotency IdempotencyStore
	providerOps ProviderOperationRepository
	payments    PaymentRepository
	attempts    AttemptRepository
	history     HistoryRepository
	refunds     RefundRepository
	events      EventPublisher
	gateway     providers.Gateway
	uow         UnitOfWork
	clock       Clock
	ids         IDGenerator
	presenter   PaymentPresenter
	ledger      LedgerPoster
	fees        CaptureFeeSchedule
	ownerID     string
	leaseTTL    time.Duration
	retryDelay  time.Duration
	metrics     *IdempotencyMetrics
}

// NewRecoveryService validates dependencies and builds the recovery service.
func NewRecoveryService(deps RecoveryDependencies) (*RecoveryService, error) {
	if deps.Idempotency == nil || deps.ProviderOperations == nil || deps.Payments == nil ||
		deps.Attempts == nil || deps.History == nil || deps.Refunds == nil || deps.Events == nil ||
		deps.Gateway == nil || deps.UnitOfWork == nil || deps.Clock == nil || deps.IDs == nil ||
		deps.Presenter == nil || deps.Ledger == nil || deps.Fees == nil {
		return nil, errors.New("recovery service: missing dependency")
	}
	ownerID := deps.OwnerID
	if ownerID == "" {
		ownerID = "worker"
	}
	leaseTTL := deps.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = defaultIdempotencyLease
	}
	retryDelay := deps.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultRecoveryRetryDelay
	}
	return &RecoveryService{
		idempotency: deps.Idempotency,
		providerOps: deps.ProviderOperations,
		payments:    deps.Payments,
		attempts:    deps.Attempts,
		history:     deps.History,
		refunds:     deps.Refunds,
		events:      deps.Events,
		gateway:     deps.Gateway,
		uow:         deps.UnitOfWork,
		clock:       deps.Clock,
		ids:         deps.IDs,
		presenter:   deps.Presenter,
		ledger:      deps.Ledger,
		fees:        deps.Fees,
		ownerID:     ownerID,
		leaseTTL:    leaseTTL,
		retryDelay:  retryDelay,
		metrics:     deps.Metrics,
	}, nil
}

type recoveryOutcome struct {
	completed    bool
	retried      bool
	stillUnknown bool
}

// RecoverPending claims up to limit IN_PROGRESS keys with an expired lease and
// resolves each one by querying the provider with the same idempotency key
// before retrying anything. It returns a report of the run.
func (s *RecoveryService) RecoverPending(ctx context.Context, limit int) (RecoveryReport, error) {
	if limit <= 0 {
		limit = defaultRecoveryBatchSize
	}
	now := s.clock.Now()
	records, err := s.idempotency.ClaimExpired(ctx, now, s.ownerID, now.Add(s.leaseTTL), limit)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("claim expired idempotency keys: %w", err)
	}

	report := RecoveryReport{Scanned: len(records)}
	var errs []error
	for _, rec := range records {
		outcome, err := s.recoverRecord(ctx, rec)
		if err != nil {
			errs = append(errs, fmt.Errorf("recover %s/%s/%s: %w", rec.TenantID, rec.Operation, rec.Key, err))
			if releaseErr := s.release(ctx, rec); releaseErr != nil {
				errs = append(errs, releaseErr)
			}
			continue
		}
		if outcome.completed {
			report.Completed++
		}
		if outcome.retried {
			report.Retried++
		}
		if outcome.stillUnknown {
			report.StillUnknown++
		}
	}
	s.observe(report)
	return report, errors.Join(errs...)
}

// ResolveUnknown leases UNKNOWN authorization payments through their stored
// idempotency key and resolves each one by querying GetStatus on the same
// provider with the same idempotency key. A confirmed success or failure
// settles the payment and updates the stored response; a provider that has no
// record of the operation fails the attempt with no external effect; an
// uncertain provider answer releases the lease for a later run.
func (s *RecoveryService) ResolveUnknown(ctx context.Context, limit int) (RecoveryReport, error) {
	if limit <= 0 {
		limit = defaultRecoveryBatchSize
	}
	now := s.clock.Now()
	records, err := s.idempotency.ClaimUnknown(ctx, now, s.ownerID, now.Add(s.leaseTTL), limit)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("claim unknown authorizations: %w", err)
	}
	report := RecoveryReport{Scanned: len(records)}
	var errs []error
	for _, rec := range records {
		outcome, err := s.resolveUnknownRecord(ctx, rec)
		if err != nil {
			errs = append(errs, fmt.Errorf("resolve unknown %s/%s/%s: %w", rec.TenantID, rec.Operation, rec.Key, err))
			if releaseErr := s.release(ctx, rec); releaseErr != nil {
				errs = append(errs, releaseErr)
			}
			report.StillUnknown++
			continue
		}
		if outcome.completed {
			report.Completed++
			report.Resolved++
		}
		if outcome.stillUnknown {
			report.StillUnknown++
		}
	}
	s.observe(report)
	return report, errors.Join(errs...)
}

func (s *RecoveryService) resolveUnknownRecord(ctx context.Context, rec IdempotencyRecord) (recoveryOutcome, error) {
	payment, err := s.getPayment(ctx, rec.TenantID, rec.ResourceID)
	if err != nil {
		if errors.Is(err, ErrPaymentNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}
	if payment.Status != domain.PaymentUnknown {
		if isTerminalPaymentStatus(payment.Status) {
			if err := s.finishResolvedRecord(ctx, rec, payment); err != nil {
				return recoveryOutcome{}, err
			}
			return recoveryOutcome{completed: true}, nil
		}
		return s.releaseUnknown(ctx, rec)
	}
	attempt, err := s.latestAttempt(ctx, rec.TenantID, payment.ID)
	if err != nil {
		if errors.Is(err, ErrAttemptNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}
	op, err := s.getProviderOperation(ctx, rec.TenantID, attempt.ID)
	if err != nil {
		if errors.Is(err, ErrProviderOperationNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}
	status, err := s.gateway.GetStatus(ctx, providers.StatusRequest{
		ProviderID:     op.ProviderID,
		IdempotencyKey: op.IdempotencyKey,
	})
	if err != nil {
		return s.releaseUnknown(ctx, rec)
	}
	switch status.Status {
	case providers.StatusSucceeded, providers.StatusFailed:
		result := mapProviderResult(status, nil)
		return s.settleUnknown(ctx, rec, payment, attempt, op, result)
	case providers.StatusNotFound:
		result := domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: domain.FailureUnavailable}
		return s.settleUnknown(ctx, rec, payment, attempt, op, result)
	default:
		return s.releaseUnknown(ctx, rec)
	}
}

func (s *RecoveryService) settleUnknown(
	ctx context.Context,
	rec IdempotencyRecord,
	payment domain.PaymentIntent,
	attempt domain.PaymentAttempt,
	op ProviderOperation,
	result domain.AttemptResult,
) (recoveryOutcome, error) {
	var completion *attemptCompletion
	if op.Type == domain.OperationAuthorize {
		completion = &attemptCompletion{
			tenantID:  rec.TenantID,
			operation: rec.Operation,
			key:       rec.Key,
			presenter: s.presenter.Authorized,
		}
	}
	_, err := settleAttemptTx(ctx, settlementDeps{
		payments:    s.payments,
		attempts:    s.attempts,
		history:     s.history,
		providerOps: s.providerOps,
		idempotency: s.idempotency,
		uow:         s.uow,
		ids:         s.ids,
		ledger:      s.ledger,
		fees:        s.fees,
		events:      s.events,
	}, s.clock.Now(), rec.TenantID, payment.ID, attempt.ID, recoveryReasonPrefix(op.Type), result,
		func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyEvidence(op.Type, r, now)
		}, completion)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidTransition) || errors.Is(err, ErrVersionConflict) {
			current, getErr := s.getPayment(ctx, rec.TenantID, payment.ID)
			if getErr == nil && current.Status != domain.PaymentUnknown && isTerminalPaymentStatus(current.Status) {
				if finishErr := s.finishResolvedRecord(ctx, rec, current); finishErr != nil {
					return recoveryOutcome{}, finishErr
				}
				return recoveryOutcome{completed: true}, nil
			}
		}
		return recoveryOutcome{}, err
	}
	if op.Type != domain.OperationAuthorize {
		if err := s.preserveCompletedResponse(ctx, rec); err != nil {
			return recoveryOutcome{}, err
		}
	}
	return recoveryOutcome{completed: true}, nil
}

func (s *RecoveryService) finishResolvedRecord(ctx context.Context, rec IdempotencyRecord, payment domain.PaymentIntent) error {
	if rec.ResponseStatus == 202 {
		_, err := s.completeStoredResponse(ctx, rec, payment)
		return err
	}
	return s.preserveCompletedResponse(ctx, rec)
}

func (s *RecoveryService) preserveCompletedResponse(ctx context.Context, rec IdempotencyRecord) error {
	err := s.uow.WithinTenantTx(ctx, rec.TenantID, func(ctx context.Context) error {
		completeErr := s.idempotency.Complete(ctx, rec.TenantID, rec.Operation, rec.Key, StoredResponse{
			Status:      rec.ResponseStatus,
			ContentType: rec.ResponseContentType,
			Body:        rec.ResponseBody,
		})
		if errors.Is(completeErr, ErrIdempotencyRecordNotFound) {
			return nil
		}
		return completeErr
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *RecoveryService) latestAttempt(ctx context.Context, tenantID, paymentID string) (domain.PaymentAttempt, error) {
	var attempt domain.PaymentAttempt
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		attempt, getErr = s.attempts.LatestByPayment(ctx, tenantID, paymentID)
		return getErr
	})
	if err != nil {
		return domain.PaymentAttempt{}, err
	}
	return attempt, nil
}

// ResolveOpenRefunds queries the provider with the refund's stable key for up
// to limit PROCESSING and UNKNOWN refunds and resolves each one from evidence:
// a succeeded operation settles the refund, a failed operation releases the
// reservation, and a PROCESSING refund unknown to the provider is retried with
// the same stable key. UNKNOWN refunds not found at the provider release their
// reservation. Refunds with an uncertain provider answer remain open for the
// next run.
func (s *RecoveryService) ResolveOpenRefunds(ctx context.Context, limit int) (RecoveryReport, error) {
	if limit <= 0 {
		limit = defaultRecoveryBatchSize
	}
	refunds, err := s.refunds.ListOpenRefunds(ctx, limit)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("list open refunds: %w", err)
	}
	report := RecoveryReport{Scanned: len(refunds)}
	var errs []error
	for _, refund := range refunds {
		completed, err := s.resolveOpenRefund(ctx, refund)
		if err != nil {
			report.StillUnknown++
			errs = append(errs, err)
			continue
		}
		if completed {
			report.Completed++
		} else {
			report.StillUnknown++
		}
	}
	return report, errors.Join(errs...)
}

func (s *RecoveryService) resolveOpenRefund(ctx context.Context, refund domain.Refund) (bool, error) {
	status, err := s.gateway.GetStatus(ctx, providers.StatusRequest{
		ProviderID:     refund.ProviderID,
		IdempotencyKey: providerRefundIdempotencyKey(refund.ID),
	})
	if err != nil {
		return false, fmt.Errorf("query refund %s status: %w", refund.ID, err)
	}
	cmd := ResolveRefundCommand{
		TenantID:          refund.TenantID,
		RefundID:          refund.ID,
		ProviderReference: status.ProviderReference,
	}
	switch status.Status {
	case providers.StatusSucceeded:
		cmd.Outcome = "SETTLED"
	case providers.StatusFailed:
		cmd.Outcome = "FAILED"
	case providers.StatusNotFound:
		if refund.Status == domain.RefundProcessing {
			// The process may have died after reserving but before calling the
			// provider. Re-drive the operation with the same stable key; the
			// provider is idempotent and returns the original result if it had
			// already processed it.
			result, callErr := s.gateway.Refund(ctx, providers.RefundRequest{
				ProviderID:     refund.ProviderID,
				IdempotencyKey: providerRefundIdempotencyKey(refund.ID),
				PaymentID:      refund.PaymentID,
				RefundID:       refund.ID,
				Amount: providers.Amount{
					MinorUnits: refund.Amount.MinorUnits,
					Currency:   string(refund.Amount.Currency),
				},
			})
			attempt := mapProviderResult(result, callErr)
			switch attempt.Status {
			case domain.AttemptSucceeded:
				cmd.Outcome = "SETTLED"
				cmd.ProviderReference = attempt.ProviderReference
			case domain.AttemptFailed:
				cmd.Outcome = "FAILED"
			default:
				return false, nil
			}
		} else {
			cmd.Outcome = "FAILED"
		}
	default:
		return false, nil
	}
	if err := s.refundDeps().resolveFromEvidence(ctx, cmd); err != nil {
		return false, fmt.Errorf("resolve refund %s: %w", refund.ID, err)
	}
	return true, nil
}

func (s *RecoveryService) refundDeps() refundDeps {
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

func (s *RecoveryService) recoverRecord(ctx context.Context, rec IdempotencyRecord) (recoveryOutcome, error) {
	if rec.Operation == OperationRefundPayment {
		return s.recoverRefundRecord(ctx, rec)
	}
	if rec.Operation != OperationAuthorizePayment {
		return s.releaseUnknown(ctx, rec)
	}

	payment, err := s.getPayment(ctx, rec.TenantID, rec.ResourceID)
	if err != nil {
		if errors.Is(err, ErrPaymentNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}
	if payment.Status != domain.PaymentProcessing {
		if isTerminalPaymentStatus(payment.Status) {
			if _, err := s.completeStoredResponse(ctx, rec, payment); err != nil {
				return recoveryOutcome{}, err
			}
			return recoveryOutcome{completed: true}, nil
		}
		return s.releaseUnknown(ctx, rec)
	}

	attemptID := payment.PendingAttemptID
	if attemptID == "" {
		return s.releaseUnknown(ctx, rec)
	}
	op, err := s.getProviderOperation(ctx, rec.TenantID, attemptID)
	if err != nil {
		if errors.Is(err, ErrProviderOperationNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}

	status, err := s.gateway.GetStatus(ctx, providers.StatusRequest{
		ProviderID:     op.ProviderID,
		IdempotencyKey: op.IdempotencyKey,
	})
	if err != nil {
		if providerNoEffect(err) {
			return s.retryOperation(ctx, rec, payment, op)
		}
		return s.releaseUnknown(ctx, rec)
	}

	switch status.Status {
	case providers.StatusSucceeded, providers.StatusFailed:
		result := mapProviderResult(status, nil)
		return s.settleResolved(ctx, rec, payment, op, result, false)
	case providers.StatusNotFound:
		return s.retryOperation(ctx, rec, payment, op)
	default:
		return s.releaseUnknown(ctx, rec)
	}
}

func (s *RecoveryService) retryOperation(ctx context.Context, rec IdempotencyRecord, payment domain.PaymentIntent, op ProviderOperation) (recoveryOutcome, error) {
	var (
		result  providers.OperationResult
		callErr error
	)
	switch op.Type {
	case domain.OperationAuthorize:
		result, callErr = s.gateway.Authorize(ctx, providers.AuthorizeRequest{
			ProviderID:     op.ProviderID,
			IdempotencyKey: op.IdempotencyKey,
			PaymentID:      payment.ID,
			Reference:      payment.Reference,
			Amount: providers.Amount{
				MinorUnits: payment.Amount.MinorUnits,
				Currency:   string(payment.Amount.Currency),
			},
		})
	case domain.OperationCapture:
		result, callErr = s.gateway.Capture(ctx, providers.CaptureRequest{
			ProviderID:     op.ProviderID,
			IdempotencyKey: op.IdempotencyKey,
			PaymentID:      payment.ID,
			Amount: providers.Amount{
				MinorUnits: payment.Amount.MinorUnits,
				Currency:   string(payment.Amount.Currency),
			},
		})
	case domain.OperationCancel:
		result, callErr = s.gateway.Cancel(ctx, providers.CancelRequest{
			ProviderID:     op.ProviderID,
			IdempotencyKey: op.IdempotencyKey,
			PaymentID:      payment.ID,
		})
	default:
		return s.releaseUnknown(ctx, rec)
	}
	attemptResult := mapProviderResult(result, callErr)
	return s.settleResolved(ctx, rec, payment, op, attemptResult, true)
}

func (s *RecoveryService) settleResolved(ctx context.Context, rec IdempotencyRecord, payment domain.PaymentIntent, op ProviderOperation, result domain.AttemptResult, retried bool) (recoveryOutcome, error) {
	if _, err := s.settle(ctx, rec, payment, op, result); err != nil {
		if errors.Is(err, domain.ErrInvalidTransition) {
			current, getErr := s.getPayment(ctx, rec.TenantID, rec.ResourceID)
			if getErr == nil && current.Status != domain.PaymentProcessing {
				if _, completeErr := s.completeStoredResponse(ctx, rec, current); completeErr != nil {
					return recoveryOutcome{}, completeErr
				}
				return recoveryOutcome{completed: true, retried: retried}, nil
			}
		}
		return recoveryOutcome{}, err
	}
	return recoveryOutcome{completed: true, retried: retried}, nil
}

func (s *RecoveryService) recoverRefundRecord(ctx context.Context, rec IdempotencyRecord) (recoveryOutcome, error) {
	refund, err := s.getRefund(ctx, rec.TenantID, rec.ResourceID)
	if err != nil {
		if errors.Is(err, ErrRefundNotFound) {
			return s.releaseUnknown(ctx, rec)
		}
		return recoveryOutcome{}, err
	}
	if !refund.Status.IsFinal() {
		completed, err := s.resolveOpenRefund(ctx, refund)
		if err != nil {
			return recoveryOutcome{}, err
		}
		if !completed {
			return s.releaseUnknown(ctx, rec)
		}
		refund, err = s.getRefund(ctx, rec.TenantID, rec.ResourceID)
		if err != nil {
			return recoveryOutcome{}, err
		}
	}
	if !refund.Status.IsFinal() {
		return s.releaseUnknown(ctx, rec)
	}
	if _, err := s.completeStoredRefund(ctx, rec, refund); err != nil {
		return recoveryOutcome{}, err
	}
	return recoveryOutcome{completed: true}, nil
}

func (s *RecoveryService) completeStoredRefund(ctx context.Context, rec IdempotencyRecord, refund domain.Refund) (domain.Refund, error) {
	response, err := s.presenter.Refunded(refund)
	if err != nil {
		return domain.Refund{}, err
	}
	err = s.uow.WithinTenantTx(ctx, rec.TenantID, func(ctx context.Context) error {
		if err := s.idempotency.Complete(ctx, rec.TenantID, rec.Operation, rec.Key, response); err != nil {
			if errors.Is(err, ErrIdempotencyRecordNotFound) {
				return nil
			}
			return err
		}
		return nil
	})
	if err != nil {
		return domain.Refund{}, err
	}
	return refund, nil
}

func (s *RecoveryService) settle(ctx context.Context, rec IdempotencyRecord, payment domain.PaymentIntent, op ProviderOperation, result domain.AttemptResult) (domain.PaymentIntent, error) {
	apply := applyAttemptResult(op.Type, op.AttemptID)
	if apply == nil {
		return domain.PaymentIntent{}, fmt.Errorf("unsupported provider operation type %q", op.Type)
	}
	completion := &attemptCompletion{
		tenantID:  rec.TenantID,
		operation: rec.Operation,
		key:       rec.Key,
		presenter: s.presenter.Authorized,
	}
	return settleAttemptTx(ctx, settlementDeps{
		payments:    s.payments,
		attempts:    s.attempts,
		history:     s.history,
		providerOps: s.providerOps,
		idempotency: s.idempotency,
		uow:         s.uow,
		ids:         s.ids,
		ledger:      s.ledger,
		fees:        s.fees,
		events:      s.events,
	}, s.clock.Now(), rec.TenantID, payment.ID, op.AttemptID, recoveryReasonPrefix(op.Type), result, apply, completion)
}

func (s *RecoveryService) completeStoredResponse(ctx context.Context, rec IdempotencyRecord, payment domain.PaymentIntent) (domain.PaymentIntent, error) {
	response, err := s.presenter.Authorized(payment)
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	err = s.uow.WithinTenantTx(ctx, rec.TenantID, func(ctx context.Context) error {
		if err := s.idempotency.Complete(ctx, rec.TenantID, rec.Operation, rec.Key, response); err != nil {
			if errors.Is(err, ErrIdempotencyRecordNotFound) {
				return nil
			}
			return err
		}
		return nil
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	return payment, nil
}

func (s *RecoveryService) releaseUnknown(ctx context.Context, rec IdempotencyRecord) (recoveryOutcome, error) {
	if err := s.release(ctx, rec); err != nil {
		return recoveryOutcome{}, err
	}
	return recoveryOutcome{stillUnknown: true}, nil
}

func (s *RecoveryService) release(ctx context.Context, rec IdempotencyRecord) error {
	leaseUntil := s.clock.Now().Add(s.retryDelay)
	err := s.uow.WithinTenantTx(ctx, rec.TenantID, func(ctx context.Context) error {
		return s.idempotency.Release(ctx, rec.TenantID, rec.Operation, rec.Key, s.ownerID, leaseUntil)
	})
	if err != nil {
		return fmt.Errorf("release idempotency lease: %w", err)
	}
	return nil
}

func (s *RecoveryService) getPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentIntent, error) {
	var payment domain.PaymentIntent
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		payment, getErr = s.payments.Get(ctx, tenantID, paymentID)
		return getErr
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	return payment, nil
}

func (s *RecoveryService) getRefund(ctx context.Context, tenantID, refundID string) (domain.Refund, error) {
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

func (s *RecoveryService) getProviderOperation(ctx context.Context, tenantID, attemptID string) (ProviderOperation, error) {
	var op ProviderOperation
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var getErr error
		op, getErr = s.providerOps.GetByAttempt(ctx, tenantID, attemptID)
		return getErr
	})
	if err != nil {
		return ProviderOperation{}, err
	}
	return op, nil
}

func (s *RecoveryService) observe(report RecoveryReport) {
	if s.metrics == nil {
		return
	}
	s.metrics.ObserveRecovery(report)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if count, err := s.idempotency.CountInProgress(ctx); err == nil {
		s.metrics.ObserveInProgress(count)
	}
}

func providerNoEffect(err error) bool {
	var providerErr *providers.Error
	return errors.As(err, &providerErr) && providerErr.Class == providers.ErrorClassNoEffect
}

func isTerminalPaymentStatus(status domain.PaymentStatus) bool {
	switch status {
	case domain.PaymentAuthorized, domain.PaymentCaptured, domain.PaymentFailed,
		domain.PaymentCanceled, domain.PaymentUnknown, domain.PaymentPartiallyRefunded, domain.PaymentRefunded:
		return true
	default:
		return false
	}
}

func recoveryReasonPrefix(op domain.AttemptOperation) string {
	switch op {
	case domain.OperationAuthorize:
		return "recovery_authorization"
	case domain.OperationCapture:
		return "recovery_capture"
	case domain.OperationCancel:
		return "recovery_cancellation"
	default:
		return "recovery_" + string(op)
	}
}
