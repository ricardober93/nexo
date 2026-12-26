package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ricardober93/nexo/internal/payments/domain"
)

// TimelineLedgerPosting is a neutral projection of a ledger posting exposed
// to the payments timeline.
type TimelineLedgerPosting struct {
	AccountID  string
	Direction  string
	MinorUnits int64
	Currency   string
}

// TimelineLedgerEntry is a neutral projection of a journal entry exposed to
// the payments timeline.
type TimelineLedgerEntry struct {
	ID          string
	PaymentID   string
	Currency    string
	SourceType  string
	SourceID    string
	ReversalOf  string
	Description string
	Postings    []TimelineLedgerPosting
	CreatedAt   time.Time
}

// TimelineWebhookDelivery is a neutral projection of a webhook delivery
// exposed to the payments timeline.
type TimelineWebhookDelivery struct {
	ID             string
	EndpointID     string
	EventID        string
	EventType      string
	Status         string
	Attempts       int
	NextAttemptAt  time.Time
	LastStatusCode int
	LastError      string
	CreatedAt      time.Time
	DeliveredAt    *time.Time
}

// TimelineRoutingExclusion explains why a provider was discarded.
type TimelineRoutingExclusion struct {
	ProviderID string
	Reason     string
}

// TimelineRoutingDecision is a neutral projection of the routing decision
// recorded for a payment.
type TimelineRoutingDecision struct {
	Operation     string
	ProviderID    string
	PolicyID      string
	PolicyVersion int
	Ranked        []string
	Excluded      []TimelineRoutingExclusion
	Explanation   string
}

// TimelineReader collects the cross-module evidence of a payment through
// application contracts. Implementations live in adapters.
type TimelineReader interface {
	ListLedgerEntries(ctx context.Context, tenantID, paymentID string) ([]TimelineLedgerEntry, error)
	ListWebhookDeliveries(ctx context.Context, tenantID, paymentID string) ([]TimelineWebhookDelivery, error)
	LatestRoutingDecision(ctx context.Context, tenantID, paymentID string) (*TimelineRoutingDecision, error)
}

// PaymentTimeline aggregates the investigation view of a payment.
type PaymentTimeline struct {
	Transitions        []domain.StatusTransition
	Attempts           []domain.PaymentAttempt
	ProviderOperations []ProviderOperation
	LedgerEntries      []TimelineLedgerEntry
	WebhookDeliveries  []TimelineWebhookDelivery
	RoutingDecision    *TimelineRoutingDecision
}

// ListPaymentsQuery filters and paginates the payments of a tenant.
type ListPaymentsQuery struct {
	TenantID    string
	Status      string
	MerchantID  string
	CreatedFrom *time.Time
	CreatedTo   *time.Time
	Cursor      string
	Limit       int
}

// ListPayments returns a page of payments ordered by created_at DESC, id DESC.
func (s *PaymentService) ListPayments(ctx context.Context, q ListPaymentsQuery) (Page[domain.PaymentIntent], error) {
	if q.TenantID == "" {
		return Page[domain.PaymentIntent]{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	if q.Status != "" && !domain.PaymentStatus(q.Status).IsValid() {
		return Page[domain.PaymentIntent]{}, fmt.Errorf("%w: unknown payment status %q", domain.ErrInvalidArgument, q.Status)
	}
	if q.CreatedFrom != nil && q.CreatedTo != nil && q.CreatedFrom.After(*q.CreatedTo) {
		return Page[domain.PaymentIntent]{}, fmt.Errorf("%w: created_from must not be after created_to", domain.ErrInvalidArgument)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	var after *PaymentCursor
	if q.Cursor != "" {
		cursor, err := decodePaymentCursor(q.Cursor)
		if err != nil {
			return Page[domain.PaymentIntent]{}, err
		}
		after = &cursor
	}
	var payments []domain.PaymentIntent
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		var listErr error
		payments, listErr = s.payments.List(ctx, q.TenantID, PaymentFilter{
			Status: q.Status, MerchantID: q.MerchantID,
			CreatedFrom: q.CreatedFrom, CreatedTo: q.CreatedTo,
		}, after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.PaymentIntent]{}, err
	}
	page := Page[domain.PaymentIntent]{Data: payments}
	if len(payments) > limit {
		page.Data = payments[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodePaymentCursor(PaymentCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.PaymentIntent{}
	}
	return page, nil
}

// GetPaymentTimeline returns the investigation timeline of a payment scoped to
// its tenant. The payment must exist in the tenant before any evidence is read.
func (s *PaymentService) GetPaymentTimeline(ctx context.Context, tenantID, paymentID string) (PaymentTimeline, error) {
	if tenantID == "" || paymentID == "" {
		return PaymentTimeline{}, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	if s.timeline == nil {
		return PaymentTimeline{}, errors.New("payment service: timeline reader is not configured")
	}
	var timeline PaymentTimeline
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		if _, err := s.payments.Get(ctx, tenantID, paymentID); err != nil {
			return err
		}
		transitions, err := s.history.ListByPayment(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		attempts, err := s.attempts.ListByPayment(ctx, tenantID, paymentID, nil, maxPageLimit)
		if err != nil {
			return err
		}
		operations, err := s.providerOps.ListByPayment(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		ledgerEntries, err := s.timeline.ListLedgerEntries(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		deliveries, err := s.timeline.ListWebhookDeliveries(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		decision, err := s.timeline.LatestRoutingDecision(ctx, tenantID, paymentID)
		if err != nil {
			return err
		}
		timeline = PaymentTimeline{
			Transitions:        transitions,
			Attempts:           attempts,
			ProviderOperations: operations,
			LedgerEntries:      ledgerEntries,
			WebhookDeliveries:  deliveries,
			RoutingDecision:    decision,
		}
		return nil
	})
	if err != nil {
		return PaymentTimeline{}, err
	}
	if timeline.Transitions == nil {
		timeline.Transitions = []domain.StatusTransition{}
	}
	if timeline.Attempts == nil {
		timeline.Attempts = []domain.PaymentAttempt{}
	}
	if timeline.ProviderOperations == nil {
		timeline.ProviderOperations = []ProviderOperation{}
	}
	if timeline.LedgerEntries == nil {
		timeline.LedgerEntries = []TimelineLedgerEntry{}
	}
	if timeline.WebhookDeliveries == nil {
		timeline.WebhookDeliveries = []TimelineWebhookDelivery{}
	}
	return timeline, nil
}

func encodePaymentCursor(c PaymentCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodePaymentCursor(raw string) (PaymentCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return PaymentCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return PaymentCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return PaymentCursor{}, ErrInvalidCursor
	}
	return PaymentCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
