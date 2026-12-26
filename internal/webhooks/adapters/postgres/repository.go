// Package postgres implements webhook persistence over PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/internal/webhooks/application"
	"github.com/ricardober93/nexo/internal/webhooks/domain"
)

// Repository persists endpoints and deliveries.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository builds a repository over a pgx pool.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) Create(ctx context.Context, e domain.Endpoint) error {
	if err := postgres.RequireTenant(e.TenantID); err != nil {
		return err
	}
	_, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO webhooks_endpoints (
			id, tenant_id, merchant_id, url, event_types, secret_ciphertext, active, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		e.ID, e.TenantID, e.MerchantID, e.URL, e.EventTypes, e.SecretCiphertext, e.Active, e.CreatedAt.UTC())
	if err != nil {
		return fmt.Errorf("create webhook endpoint: %w", err)
	}
	return nil
}

func (r *Repository) List(ctx context.Context, tenantID string) ([]domain.Endpoint, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := postgres.Querier(ctx, r.pool).Query(ctx, `
		SELECT id, tenant_id, merchant_id, url, event_types, secret_ciphertext, active, created_at
		FROM webhooks_endpoints
		WHERE tenant_id = $1 AND deleted_at IS NULL
		ORDER BY created_at ASC, id ASC`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list webhook endpoints: %w", err)
	}
	defer rows.Close()
	out := make([]domain.Endpoint, 0)
	for rows.Next() {
		var e domain.Endpoint
		if err := rows.Scan(&e.ID, &e.TenantID, &e.MerchantID, &e.URL, &e.EventTypes, &e.SecretCiphertext, &e.Active, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Repository) Get(ctx context.Context, tenantID, id string) (domain.Endpoint, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Endpoint{}, err
	}
	var e domain.Endpoint
	err := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT id, tenant_id, merchant_id, url, event_types, secret_ciphertext, active, created_at
		FROM webhooks_endpoints
		WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL`, tenantID, id).Scan(
		&e.ID, &e.TenantID, &e.MerchantID, &e.URL, &e.EventTypes, &e.SecretCiphertext, &e.Active, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Endpoint{}, application.ErrEndpointNotFound
	}
	if err != nil {
		return domain.Endpoint{}, fmt.Errorf("get webhook endpoint: %w", err)
	}
	return e, nil
}

func (r *Repository) Delete(ctx context.Context, tenantID, id string, now time.Time) error {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return err
	}
	tag, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		UPDATE webhooks_endpoints SET active = false, deleted_at = $3
		WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL`, tenantID, id, now.UTC())
	if err != nil {
		return fmt.Errorf("delete webhook endpoint: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return application.ErrEndpointNotFound
	}
	return nil
}

func (r *Repository) Insert(ctx context.Context, d domain.Delivery) error {
	if err := postgres.RequireTenant(d.TenantID); err != nil {
		return err
	}
	_, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		INSERT INTO webhooks_deliveries (
			id, tenant_id, endpoint_id, event_id, event_type, payload, status, attempts,
			next_attempt_at, last_status_code, last_error, created_at, delivered_at, last_duration_ms
		) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (endpoint_id, event_id) DO NOTHING`,
		d.ID, d.TenantID, d.EndpointID, d.EventID, d.EventType, string(d.Payload), string(d.Status),
		d.Attempts, d.NextAttemptAt.UTC(), d.LastStatusCode, d.LastError, d.CreatedAt.UTC(), d.DeliveredAt)
	if err != nil {
		return fmt.Errorf("insert webhook delivery: %w", err)
	}
	return nil
}

func (r *Repository) GetDelivery(ctx context.Context, tenantID, id string) (domain.Delivery, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return domain.Delivery{}, err
	}
	row := postgres.Querier(ctx, r.pool).QueryRow(ctx, `
		SELECT id, tenant_id, endpoint_id, event_id, event_type, payload, status, attempts,
		       next_attempt_at, last_status_code, last_error, created_at, delivered_at, last_duration_ms
		FROM webhooks_deliveries WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	var d domain.Delivery
	var status string
	if err := row.Scan(&d.ID, &d.TenantID, &d.EndpointID, &d.EventID, &d.EventType, &d.Payload, &status,
		&d.Attempts, &d.NextAttemptAt, &d.LastStatusCode, &d.LastError, &d.CreatedAt, &d.DeliveredAt, &d.LastDurationMS); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Delivery{}, application.ErrDeliveryNotFound
		}
		return domain.Delivery{}, fmt.Errorf("get webhook delivery: %w", err)
	}
	d.Status = domain.DeliveryStatus(status)
	return d, nil
}

func (r *Repository) ListDeliveries(ctx context.Context, tenantID, endpointID, status string, after *application.DeliveryCursor, limit int) ([]domain.Delivery, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	var cursorAt *time.Time
	cursorID := ""
	if after != nil {
		at := after.CreatedAt.UTC()
		cursorAt = &at
		cursorID = after.ID
	}
	rows, err := postgres.Querier(ctx, r.pool).Query(ctx, `
		SELECT id, tenant_id, endpoint_id, event_id, event_type, payload, status, attempts,
		       next_attempt_at, last_status_code, last_error, created_at, delivered_at, last_duration_ms
		FROM webhooks_deliveries
		WHERE tenant_id = $1
		  AND ($2 = '' OR endpoint_id = $2)
		  AND ($3 = '' OR status = $3)
		  AND ($4::timestamptz IS NULL OR (created_at, id) > ($4, $5))
		ORDER BY created_at ASC, id ASC
		LIMIT $6`, tenantID, endpointID, status, cursorAt, cursorID, limit)
	if err != nil {
		return nil, fmt.Errorf("list webhook deliveries: %w", err)
	}
	defer rows.Close()
	return scanDeliveries(rows)
}

// ListDeliveriesByPayment returns the deliveries whose event payload references
// the payment, scoped to its tenant and ordered chronologically.
func (r *Repository) ListDeliveriesByPayment(ctx context.Context, tenantID, paymentID string) ([]domain.Delivery, error) {
	if err := postgres.RequireTenant(tenantID); err != nil {
		return nil, err
	}
	rows, err := postgres.Querier(ctx, r.pool).Query(ctx, `
		SELECT id, tenant_id, endpoint_id, event_id, event_type, payload, status, attempts,
		       next_attempt_at, last_status_code, last_error, created_at, delivered_at, last_duration_ms
		FROM webhooks_deliveries
		WHERE tenant_id = $1 AND payload->>'payment_id' = $2
		ORDER BY created_at ASC, id ASC`, tenantID, paymentID)
	if err != nil {
		return nil, fmt.Errorf("list webhook deliveries by payment: %w", err)
	}
	defer rows.Close()
	return scanDeliveries(rows)
}

func (r *Repository) ListPending(ctx context.Context, now time.Time, limit int) ([]domain.Delivery, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, tenant_id, endpoint_id, event_id, event_type, payload, status, attempts,
		       next_attempt_at, last_status_code, last_error, created_at, delivered_at, last_duration_ms
		FROM webhooks_deliveries
		WHERE status = 'PENDING' AND next_attempt_at <= $1
		ORDER BY next_attempt_at ASC, created_at ASC, id ASC
		LIMIT $2`, now.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("list pending webhook deliveries: %w", err)
	}
	defer rows.Close()
	return scanDeliveries(rows)
}

func scanDeliveries(rows pgx.Rows) ([]domain.Delivery, error) {
	out := make([]domain.Delivery, 0)
	for rows.Next() {
		var d domain.Delivery
		var status string
		if err := rows.Scan(&d.ID, &d.TenantID, &d.EndpointID, &d.EventID, &d.EventType, &d.Payload, &status,
			&d.Attempts, &d.NextAttemptAt, &d.LastStatusCode, &d.LastError, &d.CreatedAt, &d.DeliveredAt, &d.LastDurationMS); err != nil {
			return nil, err
		}
		d.Status = domain.DeliveryStatus(status)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *Repository) Update(ctx context.Context, d domain.Delivery) error {
	if err := postgres.RequireTenant(d.TenantID); err != nil {
		return err
	}
	tag, err := postgres.Querier(ctx, r.pool).Exec(ctx, `
		UPDATE webhooks_deliveries
		SET status = $3, attempts = $4, next_attempt_at = $5,
		    last_status_code = $6, last_error = $7, delivered_at = $8, last_duration_ms = $9
		WHERE tenant_id = $1 AND id = $2`,
		d.TenantID, d.ID, string(d.Status), d.Attempts, d.NextAttemptAt.UTC(),
		d.LastStatusCode, d.LastError, d.DeliveredAt, d.LastDurationMS)
	if err != nil {
		return fmt.Errorf("update webhook delivery: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return application.ErrDeliveryNotFound
	}
	return nil
}

var (
	_ application.EndpointStore = (*Repository)(nil)
	_ application.DeliveryStore = (*Repository)(nil)
)

// Metrics aggregates pending, dead, attempts and latency metrics across tenants.
func (r *Repository) Metrics(ctx context.Context) (application.DeliveryMetrics, error) {
	m := application.DeliveryMetrics{
		Pending: map[string]int64{}, Dead: map[string]int64{},
		Attempts: map[int]int64{}, LatencySumMS: map[int]int64{}, LatencyCount: map[int]int64{},
	}
	for _, item := range []struct {
		query string
		dst   map[string]int64
	}{
		{`SELECT endpoint_id, count(*) FROM webhooks_deliveries WHERE status = 'PENDING' GROUP BY endpoint_id`, m.Pending},
		{`SELECT endpoint_id, count(*) FROM webhooks_deliveries WHERE status = 'DEAD' GROUP BY endpoint_id`, m.Dead},
	} {
		rows, err := r.pool.Query(ctx, item.query)
		if err != nil {
			return application.DeliveryMetrics{}, fmt.Errorf("webhook metrics: %w", err)
		}
		for rows.Next() {
			var id string
			var count int64
			if err := rows.Scan(&id, &count); err != nil {
				rows.Close()
				return application.DeliveryMetrics{}, err
			}
			item.dst[id] = count
		}
		rows.Close()
	}
	rows, err := r.pool.Query(ctx, `
		SELECT last_status_code, coalesce(sum(attempts), 0), coalesce(sum(last_duration_ms), 0), count(*)
		FROM webhooks_deliveries GROUP BY last_status_code`)
	if err != nil {
		return application.DeliveryMetrics{}, fmt.Errorf("webhook latency metrics: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code int
		var attempts, sumMS, count int64
		if err := rows.Scan(&code, &attempts, &sumMS, &count); err != nil {
			return application.DeliveryMetrics{}, err
		}
		m.Attempts[code] = attempts
		m.LatencySumMS[code] = sumMS
		m.LatencyCount[code] = count
	}
	return m, rows.Err()
}
