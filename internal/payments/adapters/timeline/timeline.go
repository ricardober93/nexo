// Package timeline adapts the ledger, webhooks and routing application
// contracts into the neutral timeline projections consumed by payments.
package timeline

import (
	"context"
	"errors"
	"fmt"

	ledgerapplication "github.com/ricardober93/nexo/internal/ledger/application"
	"github.com/ricardober93/nexo/internal/payments/application"
	routingapplication "github.com/ricardober93/nexo/internal/routing/application"
	webhookapplication "github.com/ricardober93/nexo/internal/webhooks/application"
)

// Reader implements the payments TimelineReader over the ledger, webhooks and
// routing application services.
type Reader struct {
	ledger   *ledgerapplication.LedgerService
	webhooks *webhookapplication.WebhookService
	routing  *routingapplication.RoutingService
}

// NewReader builds a timeline reader from the owning module services.
func NewReader(ledger *ledgerapplication.LedgerService, webhooks *webhookapplication.WebhookService, routing *routingapplication.RoutingService) *Reader {
	return &Reader{ledger: ledger, webhooks: webhooks, routing: routing}
}

const ledgerPageLimit = 100

// ListLedgerEntries returns every journal entry of the payment with its
// postings.
func (r *Reader) ListLedgerEntries(ctx context.Context, tenantID, paymentID string) ([]application.TimelineLedgerEntry, error) {
	if r.ledger == nil {
		return nil, errors.New("timeline: ledger service is not configured")
	}
	out := make([]application.TimelineLedgerEntry, 0)
	cursor := ""
	for {
		page, err := r.ledger.ListEntries(ctx, ledgerapplication.ListEntriesQuery{
			TenantID:  tenantID,
			PaymentID: paymentID,
			Cursor:    cursor,
			Limit:     ledgerPageLimit,
		})
		if err != nil {
			return nil, fmt.Errorf("timeline ledger entries: %w", err)
		}
		for _, entry := range page.Data {
			postings := make([]application.TimelineLedgerPosting, 0, len(entry.Postings))
			for _, p := range entry.Postings {
				postings = append(postings, application.TimelineLedgerPosting{
					AccountID:  p.AccountID,
					Direction:  string(p.Direction),
					MinorUnits: p.Amount.MinorUnits,
					Currency:   p.Amount.Currency,
				})
			}
			out = append(out, application.TimelineLedgerEntry{
				ID:          entry.ID,
				PaymentID:   entry.PaymentID,
				Currency:    entry.Currency,
				SourceType:  string(entry.SourceType),
				SourceID:    entry.SourceID,
				ReversalOf:  entry.ReversalOf,
				Description: entry.Description,
				Postings:    postings,
				CreatedAt:   entry.CreatedAt.UTC(),
			})
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

// ListWebhookDeliveries returns the deliveries of events that reference the
// payment.
func (r *Reader) ListWebhookDeliveries(ctx context.Context, tenantID, paymentID string) ([]application.TimelineWebhookDelivery, error) {
	if r.webhooks == nil {
		return nil, errors.New("timeline: webhook service is not configured")
	}
	deliveries, err := r.webhooks.ListDeliveriesByPayment(ctx, tenantID, paymentID)
	if err != nil {
		return nil, fmt.Errorf("timeline webhook deliveries: %w", err)
	}
	out := make([]application.TimelineWebhookDelivery, 0, len(deliveries))
	for _, d := range deliveries {
		out = append(out, application.TimelineWebhookDelivery{
			ID:             d.ID,
			EndpointID:     d.EndpointID,
			EventID:        d.EventID,
			EventType:      d.EventType,
			Status:         string(d.Status),
			Attempts:       d.Attempts,
			NextAttemptAt:  d.NextAttemptAt.UTC(),
			LastStatusCode: d.LastStatusCode,
			LastError:      d.LastError,
			CreatedAt:      d.CreatedAt.UTC(),
			DeliveredAt:    d.DeliveredAt,
		})
	}
	return out, nil
}

// LatestRoutingDecision returns the latest routing decision of the payment, or
// nil when no decision has been recorded.
func (r *Reader) LatestRoutingDecision(ctx context.Context, tenantID, paymentID string) (*application.TimelineRoutingDecision, error) {
	if r.routing == nil {
		return nil, errors.New("timeline: routing service is not configured")
	}
	decision, err := r.routing.DecisionForPayment(ctx, tenantID, paymentID)
	if errors.Is(err, routingapplication.ErrDecisionNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("timeline routing decision: %w", err)
	}
	excluded := make([]application.TimelineRoutingExclusion, 0, len(decision.Excluded))
	for _, e := range decision.Excluded {
		excluded = append(excluded, application.TimelineRoutingExclusion{
			ProviderID: e.ProviderID,
			Reason:     e.Reason,
		})
	}
	ranked := decision.Ranked
	if ranked == nil {
		ranked = []string{}
	}
	return &application.TimelineRoutingDecision{
		Operation:     decision.Operation,
		ProviderID:    decision.ProviderID,
		PolicyID:      decision.PolicyID,
		PolicyVersion: decision.PolicyVersion,
		Ranked:        ranked,
		Excluded:      excluded,
		Explanation:   decision.Explanation,
	}, nil
}

var _ application.TimelineReader = (*Reader)(nil)
