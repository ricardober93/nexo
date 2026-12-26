package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/postgres"
)

type paymentEventPayload struct {
	PaymentID  string `json:"payment_id"`
	MerchantID string `json:"merchant_id"`
	Status     string `json:"status"`
	Amount     struct {
		MinorUnits int64  `json:"minor_units"`
		Currency   string `json:"currency"`
	} `json:"amount"`
}

// PaymentProjectionHandler projects payment events into payment_projection.
type PaymentProjectionHandler struct {
	pool *pgxpool.Pool
}

// NewPaymentProjectionHandler builds the payment projection consumer handler.
func NewPaymentProjectionHandler(pool *pgxpool.Pool) *PaymentProjectionHandler {
	return &PaymentProjectionHandler{pool: pool}
}

// Handle upserts the payment projection inside the consumer transaction.
func (h *PaymentProjectionHandler) Handle(ctx context.Context, event Event) error {
	var payload paymentEventPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return fmt.Errorf("decode payment event: %w", err)
	}
	paymentID := payload.PaymentID
	if paymentID == "" {
		paymentID = event.AggregateID
	}
	if paymentID == "" || payload.Status == "" {
		return fmt.Errorf("payment event missing payment_id or status")
	}
	currency := payload.Amount.Currency
	if currency == "" {
		currency = "EUR"
	}
	eventAt := event.OccurredAt.UTC()
	if event.OccurredAt.IsZero() {
		eventAt = time.Now().UTC()
	}
	_, err := postgres.Querier(ctx, h.pool).Exec(ctx, `
		INSERT INTO payment_projection (
			tenant_id, payment_id, merchant_id, status, amount_minor, currency, last_event_id, updated_at, last_event_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (tenant_id, payment_id) DO UPDATE
		SET merchant_id = CASE WHEN EXCLUDED.merchant_id <> '' THEN EXCLUDED.merchant_id ELSE payment_projection.merchant_id END,
		    status = EXCLUDED.status,
		    amount_minor = CASE WHEN EXCLUDED.amount_minor > 0 THEN EXCLUDED.amount_minor ELSE payment_projection.amount_minor END,
		    currency = CASE WHEN EXCLUDED.amount_minor > 0 THEN EXCLUDED.currency ELSE payment_projection.currency END,
		    last_event_id = EXCLUDED.last_event_id,
		    updated_at = EXCLUDED.updated_at,
		    last_event_at = EXCLUDED.last_event_at
		WHERE (EXCLUDED.last_event_at, EXCLUDED.last_event_id) >= (payment_projection.last_event_at, payment_projection.last_event_id)`,
		event.TenantID, paymentID, payload.MerchantID, payload.Status,
		payload.Amount.MinorUnits, currency, event.ID, eventAt, eventAt)
	if err != nil {
		return fmt.Errorf("upsert payment projection: %w", err)
	}
	return nil
}

// WebhookDispatcherHandler creates pending webhook deliveries for active
// endpoints subscribed to each payment event.
type WebhookDispatcherHandler struct {
	pool *pgxpool.Pool
	ids  idgen.UUIDv7
}

// NewWebhookDispatcherHandler builds the webhook dispatcher consumer handler.
func NewWebhookDispatcherHandler(pool *pgxpool.Pool) *WebhookDispatcherHandler {
	return &WebhookDispatcherHandler{pool: pool}
}

// Handle inserts one PENDING delivery per active subscribed endpoint, using
// the unique (endpoint_id, event_id) constraint to deduplicate.
func (h *WebhookDispatcherHandler) Handle(ctx context.Context, event Event) error {
	payload := event.Payload
	if !json.Valid(payload) {
		payload = []byte("{}")
	}
	merchantID := ""
	var meta struct {
		MerchantID string `json:"merchant_id"`
	}
	if json.Unmarshal(payload, &meta) == nil {
		merchantID = meta.MerchantID
	}
	if merchantID == "" {
		// Fail closed: events without a merchant cannot be routed safely.
		return nil
	}
	now := time.Now().UTC()
	_, err := postgres.Querier(ctx, h.pool).Exec(ctx, `
		INSERT INTO webhooks_deliveries (
			id, tenant_id, endpoint_id, event_id, event_type, payload,
			status, attempts, next_attempt_at, created_at
		)
		SELECT $1 || '_' || e.id, e.tenant_id, e.id, $2, $3, $4::jsonb,
		       'PENDING', 0, $5, $5
		FROM webhooks_endpoints e
		WHERE e.tenant_id = $6
		  AND e.active = true
		  AND e.deleted_at IS NULL
		  AND $3 = ANY(e.event_types)
		  AND e.merchant_id = $7
		ON CONFLICT (endpoint_id, event_id) DO NOTHING`,
		h.ids.NewID("whd"), event.ID, event.Type, string(payload), now, event.TenantID, merchantID)
	if err != nil {
		return fmt.Errorf("create webhook deliveries: %w", err)
	}
	return nil
}
