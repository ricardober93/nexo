package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
	"github.com/ricardober93/nexo/internal/providers"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// Dependencies groups the collaborators of PaymentService.
type Dependencies struct {
	Payments               PaymentRepository
	Attempts               AttemptRepository
	History                HistoryRepository
	Merchants              MerchantDirectory
	UnitOfWork             UnitOfWork
	Clock                  Clock
	IDs                    IDGenerator
	Gateway                providers.Gateway
	DefaultProviderID      string
	Idempotency            IdempotencyStore
	ProviderOperations     ProviderOperationRepository
	Refunds                RefundRepository
	Events                 EventPublisher
	Presenter              PaymentPresenter
	Ledger                 LedgerPoster
	Fees                   CaptureFeeSchedule
	Reconciliation         ReconciliationSource
	Router                 RouteSelector
	Risk                   RiskEvaluator
	Timeline               TimelineReader
	IdempotencyWaitTimeout time.Duration
	IdempotencyTTL         time.Duration
	IdempotencyLease       time.Duration
	OwnerID                string
}

// PaymentService implements the payment use cases.
type PaymentService struct {
	payments               PaymentRepository
	attempts               AttemptRepository
	history                HistoryRepository
	merchants              MerchantDirectory
	uow                    UnitOfWork
	clock                  Clock
	ids                    IDGenerator
	gateway                providers.Gateway
	defaultProviderID      string
	idempotency            IdempotencyStore
	providerOps            ProviderOperationRepository
	refunds                RefundRepository
	events                 EventPublisher
	presenter              PaymentPresenter
	ledger                 LedgerPoster
	fees                   CaptureFeeSchedule
	reconciliation         ReconciliationSource
	router                 RouteSelector
	risk                   RiskEvaluator
	timeline               TimelineReader
	idempotencyWaitTimeout time.Duration
	idempotencyTTL         time.Duration
	idempotencyLease       time.Duration
	ownerID                string
}

// NewPaymentService validates dependencies and builds the service.
func NewPaymentService(deps Dependencies) (*PaymentService, error) {
	if deps.Payments == nil || deps.Attempts == nil || deps.History == nil ||
		deps.Merchants == nil || deps.UnitOfWork == nil || deps.Clock == nil ||
		deps.IDs == nil || deps.Gateway == nil || deps.Idempotency == nil ||
		deps.ProviderOperations == nil || deps.Refunds == nil || deps.Events == nil ||
		deps.Presenter == nil || deps.Ledger == nil || deps.Fees == nil {
		return nil, errors.New("payment service: missing dependency")
	}
	if deps.DefaultProviderID == "" {
		return nil, errors.New("payment service: default provider id is required")
	}
	waitTimeout := deps.IdempotencyWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultIdempotencyWaitTimeout
	}
	recordTTL := deps.IdempotencyTTL
	if recordTTL <= 0 {
		recordTTL = defaultIdempotencyRecordTTL
	}
	leaseTTL := deps.IdempotencyLease
	if leaseTTL <= 0 {
		leaseTTL = defaultIdempotencyLease
	}
	ownerID := deps.OwnerID
	if ownerID == "" {
		ownerID = "api"
	}
	return &PaymentService{
		payments:               deps.Payments,
		attempts:               deps.Attempts,
		history:                deps.History,
		merchants:              deps.Merchants,
		uow:                    deps.UnitOfWork,
		clock:                  deps.Clock,
		ids:                    deps.IDs,
		gateway:                deps.Gateway,
		defaultProviderID:      deps.DefaultProviderID,
		idempotency:            deps.Idempotency,
		providerOps:            deps.ProviderOperations,
		refunds:                deps.Refunds,
		events:                 deps.Events,
		presenter:              deps.Presenter,
		ledger:                 deps.Ledger,
		fees:                   deps.Fees,
		reconciliation:         deps.Reconciliation,
		router:                 deps.Router,
		risk:                   deps.Risk,
		timeline:               deps.Timeline,
		idempotencyWaitTimeout: waitTimeout,
		idempotencyTTL:         recordTTL,
		idempotencyLease:       leaseTTL,
		ownerID:                ownerID,
	}, nil
}

// CreatePaymentCommand creates a payment intent. IdempotencyKey is mandatory.
type CreatePaymentCommand struct {
	TenantID       string
	MerchantID     string
	Reference      string
	Amount         domain.Money
	IdempotencyKey string
}

// CreatePayment validates the merchant and persists a CREATED payment. The
// idempotency reserve, the payment creation and the response snapshot are
// committed in the same short transaction; a duplicate with the same key and
// payload replays the stored response, and a different payload returns
// ErrIdempotencyConflict.
func (s *PaymentService) CreatePayment(ctx context.Context, cmd CreatePaymentCommand) (PaymentResult, error) {
	if err := validateIdempotencyKey(cmd.IdempotencyKey); err != nil {
		return PaymentResult{}, err
	}
	if cmd.TenantID == "" || cmd.MerchantID == "" {
		return PaymentResult{}, fmt.Errorf("%w: tenant and merchant are required", domain.ErrInvalidArgument)
	}
	amount, err := domain.NewMoney(cmd.Amount.MinorUnits, string(cmd.Amount.Currency))
	if err != nil {
		return PaymentResult{}, err
	}

	hash, err := CanonicalPayloadHash(createPaymentPayload{
		MerchantID: cmd.MerchantID,
		Amount:     moneyPayload{MinorUnits: amount.MinorUnits, Currency: string(amount.Currency)},
		Reference:  cmd.Reference,
	})
	if err != nil {
		return PaymentResult{}, err
	}

	now := s.clock.Now()
	paymentID := s.ids.NewID("pay")
	var (
		result   PaymentResult
		existing IdempotencyRecord
		found    bool
	)
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		exists, err := s.merchants.Exists(ctx, cmd.TenantID, cmd.MerchantID)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("%w: %s", ErrMerchantNotFound, cmd.MerchantID)
		}
		leaseUntil := now.Add(s.idempotencyLease)
		existingRecord, created, err := s.idempotency.Reserve(ctx, IdempotencyRecord{
			TenantID:       cmd.TenantID,
			Operation:      OperationCreatePayment,
			Key:            cmd.IdempotencyKey,
			RequestHash:    hash,
			State:          IdempotencyInProgress,
			ResourceID:     paymentID,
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

		payment, err := domain.NewPaymentIntent(paymentID, cmd.TenantID, cmd.MerchantID, cmd.Reference, amount, now)
		if err != nil {
			return err
		}
		if err := s.payments.Create(ctx, payment); err != nil {
			return err
		}
		if err := s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			To:         payment.Status,
			Reason:     "payment_created",
			OccurredAt: payment.CreatedAt,
		}); err != nil {
			return err
		}
		response, err := s.presenter.Created(payment)
		if err != nil {
			return err
		}
		if err := s.idempotency.Complete(ctx, cmd.TenantID, OperationCreatePayment, cmd.IdempotencyKey, response); err != nil {
			return err
		}
		result = PaymentResult{Payment: payment, ResourceID: payment.ID}
		return nil
	})
	if err != nil {
		return PaymentResult{}, err
	}
	if found {
		return s.handleExistingIdempotency(ctx, existing, hash)
	}
	return result, nil
}

// AuthorizePaymentCommand requests authorization of a payment. IdempotencyKey
// is mandatory.
type AuthorizePaymentCommand struct {
	TenantID       string
	PaymentID      string
	IdempotencyKey string
}

// AuthorizePayment reserves the idempotency key and the attempt in a short
// transaction, calls the provider outside any transaction and records the
// outcome together with the stored response in a second short transaction.
func (s *PaymentService) AuthorizePayment(ctx context.Context, cmd AuthorizePaymentCommand) (PaymentResult, error) {
	if err := validateIdempotencyKey(cmd.IdempotencyKey); err != nil {
		return PaymentResult{}, err
	}
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return PaymentResult{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}

	hash, err := CanonicalPayloadHash(authorizePayload{PaymentID: cmd.PaymentID})
	if err != nil {
		return PaymentResult{}, err
	}

	attemptID := s.ids.NewID("att")
	now := s.clock.Now()
	if s.risk != nil {
		blocked, err := s.evaluateAuthorizationRisk(ctx, cmd, hash, now)
		if err != nil {
			return PaymentResult{}, err
		}
		if blocked != nil {
			return *blocked, nil
		}
	}
	providerIDs := []string{s.defaultProviderID}
	if s.router != nil {
		var payment domain.PaymentIntent
		if err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
			var getErr error
			payment, getErr = s.payments.Get(ctx, cmd.TenantID, cmd.PaymentID)
			return getErr
		}); err != nil {
			return PaymentResult{}, err
		}
		selection, selectErr := s.router.SelectRoute(ctx, RouteSelectionCommand{
			TenantID: cmd.TenantID, PaymentID: cmd.PaymentID, Operation: "AUTHORIZE",
			Amount: payment.Amount, RequiredOperations: []string{"AUTHORIZE"},
		})
		if selectErr != nil {
			return PaymentResult{}, selectErr
		}
		if len(selection.Ranked) == 0 {
			if selection.ProviderID == "" {
				return PaymentResult{}, ErrNoEligibleProvider
			}
			selection.Ranked = []string{selection.ProviderID}
		}
		providerIDs = append([]string(nil), selection.Ranked...)
		if selection.ProviderID != "" && providerIDs[0] != selection.ProviderID {
			providerIDs = append([]string{selection.ProviderID}, providerIDs...)
		}
	}
	firstProviderID := providerIDs[0]
	var (
		reserved domain.PaymentIntent
		existing IdempotencyRecord
		found    bool
	)
	err = s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		leaseUntil := now.Add(s.idempotencyLease)
		existingRecord, created, err := s.idempotency.Reserve(ctx, IdempotencyRecord{
			TenantID:       cmd.TenantID,
			Operation:      OperationAuthorizePayment,
			Key:            cmd.IdempotencyKey,
			RequestHash:    hash,
			State:          IdempotencyInProgress,
			ResourceID:     cmd.PaymentID,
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

		payment, err := s.payments.GetForUpdate(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		expectedVersion := payment.Version
		from := payment.Status
		if err := payment.BeginAuthorization(attemptID, now); err != nil {
			return err
		}
		if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
			return err
		}

		attempt, err := domain.NewPaymentAttempt(attemptID, cmd.TenantID, cmd.PaymentID, firstProviderID, domain.OperationAuthorize, now)
		if err != nil {
			return err
		}
		if err := s.attempts.Create(ctx, attempt); err != nil {
			return err
		}
		if err := s.createProviderOperation(ctx, cmd.TenantID, payment, attemptID, domain.OperationAuthorize, now, firstProviderID, providerAuthorizePayload{
			ProviderID: firstProviderID,
			PaymentID:  payment.ID,
			Reference:  payment.Reference,
			Amount: moneyPayload{
				MinorUnits: payment.Amount.MinorUnits,
				Currency:   string(payment.Amount.Currency),
			},
		}); err != nil {
			return err
		}
		if err := s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			AttemptID:  attemptID,
			From:       from,
			To:         payment.Status,
			Reason:     "authorization_started",
			OccurredAt: payment.UpdatedAt,
		}); err != nil {
			return err
		}
		reserved = payment
		return nil
	})
	if err != nil {
		return PaymentResult{}, err
	}
	if found {
		return s.handleExistingIdempotency(ctx, existing, hash)
	}

	currentAttemptID := attemptID
	currentProviderID := firstProviderID
	var failedResult domain.AttemptResult
	for idx, nextProviderID := range providerIDs {
		if idx > 0 {
			newAttemptID := s.ids.NewID("att")
			failoverNow := s.clock.Now()
			if err := s.failoverAuthorizationAttempt(ctx, cmd.TenantID, cmd.PaymentID,
				currentAttemptID, failedResult, currentProviderID, newAttemptID, nextProviderID, failoverNow); err != nil {
				return PaymentResult{}, err
			}
			currentAttemptID = newAttemptID
			currentProviderID = nextProviderID
		}
		result, callErr := s.gateway.Authorize(ctx, providers.AuthorizeRequest{
			ProviderID:     currentProviderID,
			IdempotencyKey: providerIdempotencyKey(currentAttemptID),
			PaymentID:      reserved.ID,
			Reference:      reserved.Reference,
			Amount: providers.Amount{
				MinorUnits: reserved.Amount.MinorUnits,
				Currency:   string(reserved.Amount.Currency),
			},
		})
		attemptResult := mapProviderResult(result, callErr)
		if providerErrorIsNoEffect(callErr) && idx < len(providerIDs)-1 {
			failedResult = attemptResult
			continue
		}
		settled, err := s.settleAttempt(ctx, cmd.TenantID, cmd.PaymentID, currentAttemptID, "authorization", attemptResult,
			func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
				return p.ApplyAuthorization(currentAttemptID, r, now)
			},
			&attemptCompletion{
				tenantID:  cmd.TenantID,
				operation: OperationAuthorizePayment,
				key:       cmd.IdempotencyKey,
				presenter: s.presenter.Authorized,
			})
		if err != nil {
			return PaymentResult{}, err
		}
		return PaymentResult{Payment: settled, ResourceID: settled.ID}, nil
	}
	return PaymentResult{}, ErrNoEligibleProvider
}

func (s *PaymentService) failoverAuthorizationAttempt(
	ctx context.Context,
	tenantID, paymentID, failedAttemptID string,
	failedResult domain.AttemptResult,
	previousProviderID, nextAttemptID, nextProviderID string,
	now time.Time,
) error {
	return s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		payment, err := s.payments.GetForUpdate(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		if payment.Status != domain.PaymentProcessing || payment.PendingOperation != domain.OperationAuthorize || payment.PendingAttemptID != failedAttemptID {
			return fmt.Errorf("%w: payment is not pending authorization attempt %s", domain.ErrInvalidTransition, failedAttemptID)
		}
		attempt, err := s.attempts.GetForUpdate(ctx, tenantID, failedAttemptID)
		if err != nil {
			return err
		}
		if err := attempt.ApplyResult(failedResult, now); err != nil {
			return err
		}
		if err := s.attempts.Update(ctx, attempt); err != nil {
			return err
		}
		opState, providerReference, errorClass := providerOperationOutcome(failedResult)
		if err := s.providerOps.FinishByAttempt(ctx, tenantID, failedAttemptID, opState, providerReference, errorClass, now); err != nil {
			return err
		}
		expectedVersion := payment.Version
		if err := payment.SwitchPendingAttempt(domain.OperationAuthorize, nextAttemptID, now); err != nil {
			return err
		}
		if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
			return err
		}
		nextAttempt, err := domain.NewPaymentAttempt(nextAttemptID, tenantID, paymentID, nextProviderID, domain.OperationAuthorize, now)
		if err != nil {
			return err
		}
		if err := s.attempts.Create(ctx, nextAttempt); err != nil {
			return err
		}
		if err := s.createProviderOperation(ctx, tenantID, payment, nextAttemptID, domain.OperationAuthorize, now, nextProviderID, providerAuthorizePayload{
			ProviderID: nextProviderID,
			PaymentID:  payment.ID,
			Reference:  payment.Reference,
			Amount: moneyPayload{
				MinorUnits: payment.Amount.MinorUnits,
				Currency:   string(payment.Amount.Currency),
			},
		}); err != nil {
			return err
		}
		return s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			AttemptID:  nextAttemptID,
			From:       payment.Status,
			To:         payment.Status,
			Reason:     fmt.Sprintf("authorization_failover_from_%s_no_effect", previousProviderID),
			OccurredAt: payment.UpdatedAt,
		})
	})
}

func providerErrorIsNoEffect(err error) bool {
	if err == nil {
		return false
	}
	var providerErr *providers.Error
	if errors.As(err, &providerErr) {
		return providerErr.Class == providers.ErrorClassNoEffect
	}
	return false
}

// CapturePaymentCommand requests the single full capture of an authorized
// payment. Amount is optional; when present it must equal the authorized amount.
type CapturePaymentCommand struct {
	TenantID  string
	PaymentID string
	Amount    *domain.Money
}

// CapturePayment reserves the capture attempt in a short transaction, calls the
// provider outside any transaction and settles the outcome in a second short
// transaction.
func (s *PaymentService) CapturePayment(ctx context.Context, cmd CapturePaymentCommand) (domain.PaymentIntent, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}

	attemptID := s.ids.NewID("att")
	now := s.clock.Now()

	var (
		reserved   domain.PaymentIntent
		providerID string
	)
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		payment, err := s.payments.GetForUpdate(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		expectedVersion := payment.Version
		from := payment.Status
		amount := payment.Amount
		if cmd.Amount != nil {
			amount = *cmd.Amount
		}
		if err := payment.BeginCapture(attemptID, amount, now); err != nil {
			return err
		}
		authorizedProvider, err := s.attempts.AuthorizationProvider(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		providerID = authorizedProvider
		if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
			return err
		}

		attempt, err := domain.NewPaymentAttempt(attemptID, cmd.TenantID, cmd.PaymentID, providerID, domain.OperationCapture, now)
		if err != nil {
			return err
		}
		if err := s.attempts.Create(ctx, attempt); err != nil {
			return err
		}
		if err := s.createProviderOperation(ctx, cmd.TenantID, payment, attemptID, domain.OperationCapture, now, providerID, providerCapturePayload{
			ProviderID: providerID,
			PaymentID:  payment.ID,
			Amount: moneyPayload{
				MinorUnits: payment.Amount.MinorUnits,
				Currency:   string(payment.Amount.Currency),
			},
		}); err != nil {
			return err
		}
		if err := s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			AttemptID:  attemptID,
			From:       from,
			To:         payment.Status,
			Reason:     "capture_started",
			OccurredAt: payment.UpdatedAt,
		}); err != nil {
			return err
		}
		reserved = payment
		return nil
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}

	result, callErr := s.gateway.Capture(ctx, providers.CaptureRequest{
		ProviderID:     providerID,
		IdempotencyKey: providerIdempotencyKey(attemptID),
		PaymentID:      reserved.ID,
		Amount: providers.Amount{
			MinorUnits: reserved.Amount.MinorUnits,
			Currency:   string(reserved.Amount.Currency),
		},
	})
	attemptResult := mapProviderResult(result, callErr)

	return s.settleAttempt(ctx, cmd.TenantID, cmd.PaymentID, attemptID, "capture", attemptResult,
		func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyCapture(attemptID, r, now)
		}, nil)
}

// PaymentOperationCommand identifies a payment operation without an amount.
type PaymentOperationCommand struct {
	TenantID  string
	PaymentID string
}

// CancelPayment cancels a CREATED payment locally or, for an AUTHORIZED
// payment, calls the provider outside any transaction.
func (s *PaymentService) CancelPayment(ctx context.Context, cmd PaymentOperationCommand) (domain.PaymentIntent, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}

	attemptID := s.ids.NewID("att")
	now := s.clock.Now()

	var (
		payment       domain.PaymentIntent
		needsProvider bool
		providerID    string
	)
	err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		p, err := s.payments.GetForUpdate(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		expectedVersion := p.Version
		from := p.Status

		if p.Status == domain.PaymentCreated {
			if err := p.CancelBeforeAuthorization(now); err != nil {
				return err
			}
			if err := s.payments.Update(ctx, p, expectedVersion); err != nil {
				return err
			}
			if err := s.history.Append(ctx, domain.StatusTransition{
				ID:         s.ids.NewID("his"),
				TenantID:   p.TenantID,
				PaymentID:  p.ID,
				From:       from,
				To:         p.Status,
				Reason:     "canceled_before_authorization",
				OccurredAt: p.UpdatedAt,
			}); err != nil {
				return err
			}
			payment = p
			return nil
		}

		if err := p.BeginCancel(attemptID, now); err != nil {
			return err
		}
		authorizedProvider, err := s.attempts.AuthorizationProvider(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		providerID = authorizedProvider
		if err := s.payments.Update(ctx, p, expectedVersion); err != nil {
			return err
		}

		attempt, err := domain.NewPaymentAttempt(attemptID, cmd.TenantID, cmd.PaymentID, providerID, domain.OperationCancel, now)
		if err != nil {
			return err
		}
		if err := s.attempts.Create(ctx, attempt); err != nil {
			return err
		}
		if err := s.createProviderOperation(ctx, cmd.TenantID, p, attemptID, domain.OperationCancel, now, providerID, providerCancelPayload{
			ProviderID: providerID,
			PaymentID:  p.ID,
		}); err != nil {
			return err
		}
		if err := s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   p.TenantID,
			PaymentID:  p.ID,
			AttemptID:  attemptID,
			From:       from,
			To:         p.Status,
			Reason:     "cancellation_started",
			OccurredAt: p.UpdatedAt,
		}); err != nil {
			return err
		}
		payment = p
		needsProvider = true
		return nil
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	if !needsProvider {
		return payment, nil
	}

	result, callErr := s.gateway.Cancel(ctx, providers.CancelRequest{
		ProviderID:     providerID,
		IdempotencyKey: providerIdempotencyKey(attemptID),
		PaymentID:      payment.ID,
	})
	attemptResult := mapProviderResult(result, callErr)

	return s.settleAttempt(ctx, cmd.TenantID, cmd.PaymentID, attemptID, "cancellation", attemptResult,
		func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error {
			return p.ApplyCancel(attemptID, r, now)
		}, nil)
}

func (s *PaymentService) createProviderOperation(
	ctx context.Context,
	tenantID string,
	payment domain.PaymentIntent,
	attemptID string,
	opType domain.AttemptOperation,
	now time.Time,
	providerID string,
	payload any,
) error {
	requestHash, err := CanonicalPayloadHash(payload)
	if err != nil {
		return err
	}
	return s.providerOps.Create(ctx, ProviderOperation{
		ID:             s.ids.NewID("pop"),
		TenantID:       tenantID,
		PaymentID:      payment.ID,
		AttemptID:      attemptID,
		ProviderID:     providerID,
		Type:           opType,
		IdempotencyKey: providerIdempotencyKey(attemptID),
		RequestHash:    requestHash,
		State:          ProviderOperationPending,
		StartedAt:      now,
	})
}

func (s *PaymentService) settlementDeps() settlementDeps {
	return settlementDeps{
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
	}
}

func (s *PaymentService) settleAttempt(
	ctx context.Context,
	tenantID, paymentID, attemptID, reasonPrefix string,
	result domain.AttemptResult,
	apply func(p *domain.PaymentIntent, r domain.AttemptResult, now time.Time) error,
	completion *attemptCompletion,
) (domain.PaymentIntent, error) {
	return settleAttemptTx(ctx, s.settlementDeps(), s.clock.Now(), tenantID, paymentID, attemptID, reasonPrefix, result, apply, completion)
}

// ListReconciliationOperations exposes internal provider operations and refunds
// to the reconciliation module through the application contract.
func (s *PaymentService) ListReconciliationOperations(ctx context.Context, tenantID, providerID string, from, to time.Time) ([]ReconciliationOperation, error) {
	if s.reconciliation == nil {
		return nil, errors.New("payment service: reconciliation source is not configured")
	}
	if tenantID == "" || providerID == "" {
		return nil, fmt.Errorf("%w: tenant and provider are required", domain.ErrInvalidArgument)
	}
	var out []ReconciliationOperation
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		out, listErr = s.reconciliation.ListReconciliationOperations(ctx, tenantID, providerID, from, to)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []ReconciliationOperation{}
	}
	return out, nil
}

// GetPayment returns a payment scoped to its tenant.
func (s *PaymentService) GetPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentIntent, error) {
	if tenantID == "" || paymentID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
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

// ConfirmedStats returns the number and accumulated amount of confirmed
// payments for a merchant and currency in [from, to). It is the payments
// contract used by risk history windows.
func (s *PaymentService) ConfirmedStats(ctx context.Context, tenantID, merchantID, currency string, from, to time.Time) (int64, int64, error) {
	if tenantID == "" || merchantID == "" || currency == "" {
		return 0, 0, fmt.Errorf("%w: tenant, merchant and currency are required", domain.ErrInvalidArgument)
	}
	if to.Before(from) {
		return 0, 0, fmt.Errorf("%w: invalid time window", domain.ErrInvalidArgument)
	}
	var count, amountMinor int64
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var statsErr error
		count, amountMinor, statsErr = s.payments.ConfirmedStats(ctx, tenantID, merchantID, currency, from.UTC(), to.UTC())
		return statsErr
	})
	if err != nil {
		return 0, 0, err
	}
	return count, amountMinor, nil
}

// ListAttemptsQuery lists the attempts of a payment.
type ListAttemptsQuery struct {
	TenantID  string
	PaymentID string
	Cursor    string
	Limit     int
}

// ListAttempts returns a page of attempts in chronological order.
func (s *PaymentService) ListAttempts(ctx context.Context, q ListAttemptsQuery) (Page[domain.PaymentAttempt], error) {
	if q.TenantID == "" || q.PaymentID == "" {
		return Page[domain.PaymentAttempt]{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}

	var after *AttemptCursor
	if q.Cursor != "" {
		cursor, err := decodeAttemptCursor(q.Cursor)
		if err != nil {
			return Page[domain.PaymentAttempt]{}, err
		}
		after = &cursor
	}

	var attempts []domain.PaymentAttempt
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		if _, err := s.payments.Get(ctx, q.TenantID, q.PaymentID); err != nil {
			return err
		}
		var listErr error
		attempts, listErr = s.attempts.ListByPayment(ctx, q.TenantID, q.PaymentID, after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.PaymentAttempt]{}, err
	}

	page := Page[domain.PaymentAttempt]{Data: attempts}
	if len(attempts) > limit {
		page.Data = attempts[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeAttemptCursor(AttemptCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.PaymentAttempt{}
	}
	return page, nil
}

func mapProviderResult(result providers.OperationResult, err error) domain.AttemptResult {
	if err != nil {
		var providerErr *providers.Error
		if errors.As(err, &providerErr) {
			switch providerErr.Class {
			case providers.ErrorClassUnknownOutcome:
				return domain.AttemptResult{Status: domain.AttemptUnknown, FailureClass: domain.FailureUnknownOutcome}
			case providers.ErrorClassDefinitiveFailure:
				return domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: domain.FailureDeclined}
			default:
				return domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: domain.FailureUnavailable}
			}
		}
		return domain.AttemptResult{Status: domain.AttemptUnknown, FailureClass: domain.FailureUnknownOutcome}
	}

	switch result.Status {
	case providers.StatusSucceeded:
		return domain.AttemptResult{Status: domain.AttemptSucceeded, ProviderReference: result.ProviderReference}
	case providers.StatusFailed:
		failureClass := domain.FailureClass(result.FailureClass)
		if !failureClass.IsValid() || failureClass == domain.FailureUnknownOutcome {
			failureClass = domain.FailureDeclined
		}
		return domain.AttemptResult{Status: domain.AttemptFailed, FailureClass: failureClass}
	case providers.StatusUnknown:
		return domain.AttemptResult{Status: domain.AttemptUnknown, FailureClass: domain.FailureUnknownOutcome}
	default:
		return domain.AttemptResult{Status: domain.AttemptUnknown, FailureClass: domain.FailureUnknownOutcome}
	}
}

func encodeAttemptCursor(c AttemptCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeAttemptCursor(raw string) (AttemptCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return AttemptCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return AttemptCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return AttemptCursor{}, ErrInvalidCursor
	}
	return AttemptCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
