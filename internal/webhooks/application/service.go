package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ricardober93/nexo/internal/webhooks/domain"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// Dependencies groups the collaborators of WebhookService.
type Dependencies struct {
	Endpoints    EndpointStore
	Deliveries   DeliveryStore
	Cipher       Cipher
	Resolver     domain.Resolver
	Dispatcher   Dispatcher
	Audit        AuditRecorder
	UnitOfWork   UnitOfWork
	Clock        Clock
	IDs          IDGenerator
	AllowPrivate bool
	MaxAttempts  int
	BaseBackoff  time.Duration
	MaxBackoff   time.Duration
}

// WebhookService implements webhook registration and delivery dispatch.
type WebhookService struct {
	endpoints    EndpointStore
	deliveries   DeliveryStore
	cipher       Cipher
	resolver     domain.Resolver
	dispatcher   Dispatcher
	audit        AuditRecorder
	uow          UnitOfWork
	clock        Clock
	ids          IDGenerator
	allowPrivate bool
	maxAttempts  int
	baseBackoff  time.Duration
	maxBackoff   time.Duration
	metricsMu    sync.Mutex
	attempts     map[int]int64
	dead         map[string]int64
}

// NewWebhookService validates dependencies and builds the service.
func NewWebhookService(deps Dependencies) (*WebhookService, error) {
	if deps.Endpoints == nil || deps.Deliveries == nil || deps.Cipher == nil ||
		deps.Resolver == nil || deps.Dispatcher == nil || deps.Audit == nil ||
		deps.UnitOfWork == nil || deps.Clock == nil || deps.IDs == nil {
		return nil, fmt.Errorf("webhook service: missing dependency")
	}
	maxAttempts := deps.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	base := deps.BaseBackoff
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	maxBackoff := deps.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = time.Minute
	}
	return &WebhookService{
		endpoints: deps.Endpoints, deliveries: deps.Deliveries, cipher: deps.Cipher,
		resolver: deps.Resolver, dispatcher: deps.Dispatcher, audit: deps.Audit, uow: deps.UnitOfWork,
		clock: deps.Clock, ids: deps.IDs, allowPrivate: deps.AllowPrivate,
		maxAttempts: maxAttempts, baseBackoff: base, maxBackoff: maxBackoff,
		attempts: map[int]int64{}, dead: map[string]int64{},
	}, nil
}

// RegisterEndpointCommand registers a webhook destination.
type RegisterEndpointCommand struct {
	TenantID   string
	MerchantID string
	URL        string
	EventTypes []string
}

// RegisterEndpoint validates the destination, encrypts the signing secret and
// returns the secret exactly once.
func (s *WebhookService) RegisterEndpoint(ctx context.Context, cmd RegisterEndpointCommand) (domain.Endpoint, string, error) {
	if cmd.TenantID == "" || cmd.MerchantID == "" || len(cmd.EventTypes) == 0 {
		return domain.Endpoint{}, "", fmt.Errorf("%w: tenant, merchant and event types are required", domain.ErrInvalidArgument)
	}
	if _, err := domain.ValidateDestination(ctx, cmd.URL, s.resolver, s.allowPrivate); err != nil {
		return domain.Endpoint{}, "", fmt.Errorf("%w: %w", ErrDestination, err)
	}
	secretRaw := make([]byte, 32)
	if _, err := rand.Read(secretRaw); err != nil {
		return domain.Endpoint{}, "", fmt.Errorf("generate webhook secret: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(secretRaw)
	ciphertext, err := s.cipher.Encrypt([]byte(secret))
	if err != nil {
		return domain.Endpoint{}, "", fmt.Errorf("encrypt webhook secret: %w", err)
	}
	eventTypes := make([]string, 0, len(cmd.EventTypes))
	for _, item := range cmd.EventTypes {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			eventTypes = append(eventTypes, trimmed)
		}
	}
	now := s.clock.Now().UTC()
	endpoint := domain.Endpoint{
		ID: s.ids.NewID("whe"), TenantID: cmd.TenantID, MerchantID: cmd.MerchantID,
		URL: strings.TrimSpace(cmd.URL), EventTypes: eventTypes, SecretCiphertext: ciphertext,
		Active: true, CreatedAt: now,
	}
	if err := s.uow.WithinTenantTx(ctx, cmd.TenantID, func(ctx context.Context) error {
		return s.endpoints.Create(ctx, endpoint)
	}); err != nil {
		return domain.Endpoint{}, "", err
	}
	return endpoint, secret, nil
}

// ListEndpoints lists active endpoints of a tenant.
func (s *WebhookService) ListEndpoints(ctx context.Context, tenantID string) ([]domain.Endpoint, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	var out []domain.Endpoint
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		out, listErr = s.endpoints.List(ctx, tenantID)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.Endpoint{}
	}
	return out, nil
}

// DeleteEndpoint soft-deletes an endpoint.
func (s *WebhookService) DeleteEndpoint(ctx context.Context, tenantID, endpointID string) error {
	if tenantID == "" || endpointID == "" {
		return fmt.Errorf("%w: tenant and endpoint are required", domain.ErrInvalidArgument)
	}
	return s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		return s.endpoints.Delete(ctx, tenantID, endpointID, s.clock.Now().UTC())
	})
}

// ListDeliveriesQuery filters a page of deliveries.
type ListDeliveriesQuery struct {
	TenantID   string
	EndpointID string
	Status     string
	Cursor     string
	Limit      int
}

// ListDeliveries returns a tenant-scoped page of deliveries.
func (s *WebhookService) ListDeliveries(ctx context.Context, q ListDeliveriesQuery) (Page[domain.Delivery], error) {
	if q.TenantID == "" {
		return Page[domain.Delivery]{}, fmt.Errorf("%w: tenant is required", domain.ErrInvalidArgument)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	var after *DeliveryCursor
	if q.Cursor != "" {
		cursor, err := decodeDeliveryCursor(q.Cursor)
		if err != nil {
			return Page[domain.Delivery]{}, err
		}
		after = &cursor
	}
	var rows []domain.Delivery
	err := s.uow.WithinTenantTx(ctx, q.TenantID, func(ctx context.Context) error {
		var listErr error
		rows, listErr = s.deliveries.ListDeliveries(ctx, q.TenantID, q.EndpointID, strings.ToUpper(strings.TrimSpace(q.Status)), after, limit+1)
		return listErr
	})
	if err != nil {
		return Page[domain.Delivery]{}, err
	}
	page := Page[domain.Delivery]{Data: rows}
	if len(rows) > limit {
		page.Data = rows[:limit]
		last := page.Data[len(page.Data)-1]
		page.NextCursor = encodeDeliveryCursor(DeliveryCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	if page.Data == nil {
		page.Data = []domain.Delivery{}
	}
	return page, nil
}

// ListDeliveriesByPayment returns the deliveries of events that belong to a
// payment, scoped to its tenant and ordered chronologically.
func (s *WebhookService) ListDeliveriesByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Delivery, error) {
	if tenantID == "" || paymentID == "" {
		return nil, fmt.Errorf("%w: tenant and payment are required", domain.ErrInvalidArgument)
	}
	var rows []domain.Delivery
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		var listErr error
		rows, listErr = s.deliveries.ListDeliveriesByPayment(ctx, tenantID, paymentID)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []domain.Delivery{}
	}
	return rows, nil
}

// ReplayDelivery resets a delivery to PENDING keeping its event ID and records
// an audit entry with actor and reason.
func (s *WebhookService) ReplayDelivery(ctx context.Context, tenantID, deliveryID, actor, reason string) (domain.Delivery, error) {
	if tenantID == "" || deliveryID == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return domain.Delivery{}, fmt.Errorf("%w: tenant, delivery, actor and reason are required", domain.ErrInvalidArgument)
	}
	now := s.clock.Now().UTC()
	var replayed domain.Delivery
	err := s.uow.WithinTenantTx(ctx, tenantID, func(ctx context.Context) error {
		delivery, err := s.deliveries.GetDelivery(ctx, tenantID, deliveryID)
		if err != nil {
			return err
		}
		delivery.Status = domain.DeliveryPending
		delivery.Attempts = 0
		delivery.NextAttemptAt = now
		delivery.LastStatusCode = 0
		delivery.LastError = ""
		delivery.DeliveredAt = nil
		if err := s.deliveries.Update(ctx, delivery); err != nil {
			return err
		}
		metadata, err := json.Marshal(map[string]string{"reason": reason})
		if err != nil {
			return err
		}
		if err := s.audit.Record(ctx, tenantID, actor, "webhooks.delivery.replayed", "webhook_delivery", delivery.ID, string(metadata)); err != nil {
			return err
		}
		replayed = delivery
		return nil
	})
	if err != nil {
		return domain.Delivery{}, err
	}
	return replayed, nil
}

// DispatchPending attempts due pending deliveries with bounded retries.
func (s *WebhookService) DispatchPending(ctx context.Context, limit int) (DispatchReport, error) {
	if limit <= 0 {
		limit = defaultPageLimit
	}
	now := s.clock.Now().UTC()
	deliveries, err := s.deliveries.ListPending(ctx, now, limit)
	if err != nil {
		return DispatchReport{}, err
	}
	report := DispatchReport{Scanned: len(deliveries)}
	for _, delivery := range deliveries {
		endpoint, err := s.endpoints.Get(ctx, delivery.TenantID, delivery.EndpointID)
		if err != nil {
			continue
		}
		target, err := domain.ValidateDestination(ctx, endpoint.URL, s.resolver, s.allowPrivate)
		if err != nil {
			s.markFailed(ctx, &delivery, 0, err, now)
			report.Retried++
			continue
		}
		secret, err := s.cipher.Decrypt(endpoint.SecretCiphertext)
		if err != nil {
			s.markFailed(ctx, &delivery, 0, err, now)
			report.Retried++
			continue
		}
		timestamp := now.Unix()
		signature := domain.Sign(secret, timestamp, delivery.Payload)
		startedAt := time.Now()
		result := s.dispatcher.Send(ctx, target, domain.DeliveryRequest{
			EventID: delivery.EventID, EventType: delivery.EventType,
			Payload: delivery.Payload, Timestamp: timestamp, Signature: signature,
		})
		delivery.LastDurationMS = time.Since(startedAt).Milliseconds()
		delivery.Attempts++
		delivery.LastStatusCode = result.StatusCode
		if result.Err == nil && result.StatusCode >= 200 && result.StatusCode < 300 {
			deliveredAt := now
			delivery.Status = domain.DeliveryDelivered
			delivery.DeliveredAt = &deliveredAt
			delivery.LastError = ""
			report.Delivered++
		} else {
			errText := "non-2xx response"
			if result.Err != nil {
				errText = result.Err.Error()
			}
			s.applyFailure(&delivery, errText, now)
			if delivery.Status == domain.DeliveryDead {
				report.Dead++
			} else {
				report.Retried++
			}
		}
		s.metricsMu.Lock()
		s.attempts[delivery.LastStatusCode]++
		if delivery.Status == domain.DeliveryDead {
			s.dead[delivery.EndpointID]++
		}
		s.metricsMu.Unlock()
		if err := s.uow.WithinTenantTx(ctx, delivery.TenantID, func(ctx context.Context) error {
			return s.deliveries.Update(ctx, delivery)
		}); err != nil {
			return report, err
		}
	}
	return report, nil
}

// MetricsText renders persisted webhook metrics in Prometheus text format.
func (s *WebhookService) MetricsText(ctx context.Context) (string, error) {
	m, err := s.deliveries.Metrics(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# TYPE nexo_webhook_deliveries_pending gauge\n")
	for endpoint, count := range m.Pending {
		fmt.Fprintf(&b, "nexo_webhook_deliveries_pending{endpoint_id=\"%s\"} %d\n", endpoint, count)
	}
	b.WriteString("# TYPE nexo_webhook_deliveries_dead gauge\n")
	for endpoint, count := range m.Dead {
		fmt.Fprintf(&b, "nexo_webhook_deliveries_dead{endpoint_id=\"%s\"} %d\n", endpoint, count)
	}
	b.WriteString("# TYPE nexo_webhook_delivery_attempts_total counter\n")
	for code, count := range m.Attempts {
		fmt.Fprintf(&b, "nexo_webhook_delivery_attempts_total{status_code=\"%d\"} %d\n", code, count)
	}
	b.WriteString("# TYPE nexo_webhook_delivery_latency_seconds_sum counter\n")
	for code, sum := range m.LatencySumMS {
		fmt.Fprintf(&b, "nexo_webhook_delivery_latency_seconds_sum{status_code=\"%d\"} %g\n", code, float64(sum)/1000.0)
	}
	b.WriteString("# TYPE nexo_webhook_delivery_latency_seconds_count counter\n")
	for code, count := range m.LatencyCount {
		fmt.Fprintf(&b, "nexo_webhook_delivery_latency_seconds_count{status_code=\"%d\"} %d\n", code, count)
	}
	return b.String(), nil
}

func (s *WebhookService) markFailed(ctx context.Context, delivery *domain.Delivery, status int, cause error, now time.Time) {
	delivery.Attempts++
	delivery.LastStatusCode = status
	s.applyFailure(delivery, cause.Error(), now)
	_ = s.uow.WithinTenantTx(ctx, delivery.TenantID, func(ctx context.Context) error {
		return s.deliveries.Update(ctx, *delivery)
	})
}

func (s *WebhookService) applyFailure(delivery *domain.Delivery, reason string, now time.Time) {
	delivery.LastError = reason
	if delivery.Attempts >= s.maxAttempts {
		delivery.Status = domain.DeliveryDead
		return
	}
	delay := s.baseBackoff
	for i := 1; i < delivery.Attempts; i++ {
		if delay >= s.maxBackoff/2 {
			delay = s.maxBackoff
			break
		}
		delay *= 2
	}
	if delay > s.maxBackoff {
		delay = s.maxBackoff
	}
	jitter := time.Duration(float64(delay) * 0.2 * (float64(delivery.Attempts%5) / 5.0))
	delivery.NextAttemptAt = now.Add(delay + jitter)
	delivery.Status = domain.DeliveryPending
}

func encodeDeliveryCursor(c DeliveryCursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeDeliveryCursor(raw string) (DeliveryCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return DeliveryCursor{}, ErrInvalidCursor
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return DeliveryCursor{}, ErrInvalidCursor
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return DeliveryCursor{}, ErrInvalidCursor
	}
	return DeliveryCursor{CreatedAt: ts.UTC(), ID: parts[1]}, nil
}
