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
	Payments          PaymentRepository
	Attempts          AttemptRepository
	History           HistoryRepository
	Merchants         MerchantDirectory
	UnitOfWork        UnitOfWork
	Clock             Clock
	IDs               IDGenerator
	Gateway           providers.Gateway
	DefaultProviderID string
}

// PaymentService implements the payment use cases.
type PaymentService struct {
	payments          PaymentRepository
	attempts          AttemptRepository
	history           HistoryRepository
	merchants         MerchantDirectory
	uow               UnitOfWork
	clock             Clock
	ids               IDGenerator
	gateway           providers.Gateway
	defaultProviderID string
}

// NewPaymentService validates dependencies and builds the service.
func NewPaymentService(deps Dependencies) (*PaymentService, error) {
	if deps.Payments == nil || deps.Attempts == nil || deps.History == nil ||
		deps.Merchants == nil || deps.UnitOfWork == nil || deps.Clock == nil ||
		deps.IDs == nil || deps.Gateway == nil {
		return nil, errors.New("payment service: missing dependency")
	}
	if deps.DefaultProviderID == "" {
		return nil, errors.New("payment service: default provider id is required")
	}
	return &PaymentService{
		payments:          deps.Payments,
		attempts:          deps.Attempts,
		history:           deps.History,
		merchants:         deps.Merchants,
		uow:               deps.UnitOfWork,
		clock:             deps.Clock,
		ids:               deps.IDs,
		gateway:           deps.Gateway,
		defaultProviderID: deps.DefaultProviderID,
	}, nil
}

// CreatePaymentCommand creates a payment intent.
type CreatePaymentCommand struct {
	TenantID   string
	MerchantID string
	Reference  string
	Amount     domain.Money
}

// CreatePayment validates the merchant and persists a CREATED payment.
func (s *PaymentService) CreatePayment(ctx context.Context, cmd CreatePaymentCommand) (domain.PaymentIntent, error) {
	if cmd.TenantID == "" || cmd.MerchantID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and merchant are required", domain.ErrInvalidArgument)
	}
	amount, err := domain.NewMoney(cmd.Amount.MinorUnits, string(cmd.Amount.Currency))
	if err != nil {
		return domain.PaymentIntent{}, err
	}

	exists, err := s.merchants.Exists(ctx, cmd.TenantID, cmd.MerchantID)
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	if !exists {
		return domain.PaymentIntent{}, fmt.Errorf("%w: %s", ErrMerchantNotFound, cmd.MerchantID)
	}

	now := s.clock.Now()
	payment, err := domain.NewPaymentIntent(s.ids.NewID("pay"), cmd.TenantID, cmd.MerchantID, cmd.Reference, amount, now)
	if err != nil {
		return domain.PaymentIntent{}, err
	}

	err = s.uow.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.payments.Create(ctx, payment); err != nil {
			return err
		}
		return s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			To:         payment.Status,
			Reason:     "payment_created",
			OccurredAt: payment.CreatedAt,
		})
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	return payment, nil
}

// AuthorizePaymentCommand requests authorization of a payment.
type AuthorizePaymentCommand struct {
	TenantID  string
	PaymentID string
}

// AuthorizePayment reserves the attempt in a short transaction, calls the
// provider outside any transaction and records the outcome in a second short
// transaction.
func (s *PaymentService) AuthorizePayment(ctx context.Context, cmd AuthorizePaymentCommand) (domain.PaymentIntent, error) {
	if cmd.TenantID == "" || cmd.PaymentID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}

	attemptID := s.ids.NewID("att")
	now := s.clock.Now()

	var reserved domain.PaymentIntent
	err := s.uow.WithinTx(ctx, func(ctx context.Context) error {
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

		attempt, err := domain.NewPaymentAttempt(attemptID, cmd.TenantID, cmd.PaymentID, s.defaultProviderID, domain.OperationAuthorize, now)
		if err != nil {
			return err
		}
		if err := s.attempts.Create(ctx, attempt); err != nil {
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
		return domain.PaymentIntent{}, err
	}

	result, callErr := s.gateway.Authorize(ctx, providers.AuthorizeRequest{
		ProviderID:     s.defaultProviderID,
		IdempotencyKey: attemptID,
		PaymentID:      reserved.ID,
		Reference:      reserved.Reference,
		Amount: providers.Amount{
			MinorUnits: reserved.Amount.MinorUnits,
			Currency:   string(reserved.Amount.Currency),
		},
	})
	attemptResult := mapProviderResult(result, callErr)

	now = s.clock.Now()
	var settled domain.PaymentIntent
	err = s.uow.WithinTx(ctx, func(ctx context.Context) error {
		payment, err := s.payments.GetForUpdate(ctx, cmd.TenantID, cmd.PaymentID)
		if err != nil {
			return err
		}
		expectedVersion := payment.Version
		from := payment.Status
		if err := payment.ApplyAuthorization(attemptID, attemptResult, now); err != nil {
			return err
		}
		if err := s.payments.Update(ctx, payment, expectedVersion); err != nil {
			return err
		}

		attempt, err := s.attempts.GetForUpdate(ctx, cmd.TenantID, attemptID)
		if err != nil {
			return err
		}
		if err := attempt.ApplyResult(attemptResult, now); err != nil {
			return err
		}
		if err := s.attempts.Update(ctx, attempt); err != nil {
			return err
		}
		if err := s.history.Append(ctx, domain.StatusTransition{
			ID:         s.ids.NewID("his"),
			TenantID:   payment.TenantID,
			PaymentID:  payment.ID,
			AttemptID:  attemptID,
			From:       from,
			To:         payment.Status,
			Reason:     "authorization_" + strings.ToLower(string(attemptResult.Status)),
			OccurredAt: payment.UpdatedAt,
		}); err != nil {
			return err
		}
		settled = payment
		return nil
	})
	if err != nil {
		return domain.PaymentIntent{}, err
	}
	return settled, nil
}

// GetPayment returns a payment scoped to its tenant.
func (s *PaymentService) GetPayment(ctx context.Context, tenantID, paymentID string) (domain.PaymentIntent, error) {
	if tenantID == "" || paymentID == "" {
		return domain.PaymentIntent{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	return s.payments.Get(ctx, tenantID, paymentID)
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

	if _, err := s.payments.Get(ctx, q.TenantID, q.PaymentID); err != nil {
		return Page[domain.PaymentAttempt]{}, err
	}

	attempts, err := s.attempts.ListByPayment(ctx, q.TenantID, q.PaymentID, after, limit+1)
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
