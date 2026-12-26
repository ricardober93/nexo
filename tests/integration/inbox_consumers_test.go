package integration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	"github.com/ricardober93/nexo/internal/platform/inbox"
	platformpostgres "github.com/ricardober93/nexo/internal/platform/postgres"
	"github.com/ricardober93/nexo/migrations"
)

func ensureMigrations(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := migrations.Up(ctx, dbURL); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
}

func inboxPaymentEvent(t *testing.T, eventID, tenantID, paymentID, status string) inbox.Event {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"payment_id":  paymentID,
		"merchant_id": "mer_test",
		"status":      status,
		"amount":      map[string]any{"minor_units": 50000, "currency": "EUR"},
	})
	if err != nil {
		t.Fatalf("marshal event payload: %v", err)
	}
	return inbox.Event{
		ID:            eventID,
		TenantID:      tenantID,
		AggregateType: "payment",
		AggregateID:   paymentID,
		Type:          "payment.captured.v1",
		Version:       "v1",
		Payload:       payload,
		OccurredAt:    time.Now().UTC(),
		Topic:         "nexo.payment.captured.v1",
	}
}

func TestInboxDeduplicatesAndRollsBackAtomicEffects(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	tenantID := uniqueTenantID(t)
	seedTenant(t, tenantID)

	consumer, err := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "payment-projection",
		inbox.WithMaxAttempts(2), inbox.WithBackoff(time.Millisecond))
	if err != nil {
		t.Fatalf("NewConsumer() unexpected error = %v", err)
	}
	handler := inbox.NewPaymentProjectionHandler(pool)
	event := inboxPaymentEvent(t, newKey("evt-dup"), tenantID, "pay_inbox_dup", "CAPTURED")
	if err := consumer.Process(ctx, event, handler); err != nil {
		t.Fatalf("Process() unexpected error = %v", err)
	}
	// A duplicate event with different payload must be ignored by the inbox.
	duplicate := event
	duplicate.Payload = []byte(`{"payment_id":"pay_inbox_dup","merchant_id":"mer_test","status":"FAILED","amount":{"minor_units":50000,"currency":"EUR"}}`)
	if err := consumer.Process(ctx, duplicate, handler); err != nil {
		t.Fatalf("duplicate Process() unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_dup"); got != "CAPTURED" {
		t.Fatalf("projection status after duplicate = %s, want CAPTURED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_inbox WHERE consumer = 'payment-projection' AND event_id = $1`, event.ID); got != 1 {
		t.Fatalf("inbox rows after duplicate = %d, want 1", got)
	}

	// Fail after applying the effect: the transaction rolls back both the
	// effect and the inbox row, and the retry applies the effect once.
	attempts := 0
	failingOnce := inbox.HandlerFunc(func(ctx context.Context, event inbox.Event) error {
		attempts++
		if err := handler.Handle(ctx, event); err != nil {
			return err
		}
		if attempts == 1 {
			return errors.New("simulated failure before commit")
		}
		return nil
	})
	retryEvent := inboxPaymentEvent(t, newKey("evt-retry"), tenantID, "pay_inbox_retry", "AUTHORIZED")
	if err := consumer.Process(ctx, retryEvent, failingOnce); err != nil {
		t.Fatalf("retry Process() unexpected error = %v", err)
	}
	if attempts != 2 {
		t.Fatalf("handler attempts = %d, want 2", attempts)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_inbox WHERE consumer = 'payment-projection' AND event_id = $1`, retryEvent.ID); got != 1 {
		t.Fatalf("inbox rows after retry = %d, want 1", got)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_retry"); got != "AUTHORIZED" {
		t.Fatalf("projection status after retry = %s, want AUTHORIZED", got)
	}

	// An older event arriving later must not regress the projection.
	older := inboxPaymentEvent(t, newKey("evt-older"), tenantID, "pay_inbox_retry", "FAILED")
	older.OccurredAt = time.Now().UTC().Add(-time.Minute)
	if err := consumer.Process(ctx, older, handler); err != nil {
		t.Fatalf("older Process() unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_retry"); got != "AUTHORIZED" {
		t.Fatalf("projection status after older event = %s, want AUTHORIZED", got)
	}

	// Equal timestamps are ordered deterministically by event id.
	tieTime := time.Now().UTC()
	newerTie := inboxPaymentEvent(t, "evt_tie_z", tenantID, "pay_inbox_tie", "CAPTURED")
	newerTie.OccurredAt = tieTime
	if err := consumer.Process(ctx, newerTie, handler); err != nil {
		t.Fatalf("newer tie Process() unexpected error = %v", err)
	}
	olderTie := inboxPaymentEvent(t, "evt_tie_a", tenantID, "pay_inbox_tie", "FAILED")
	olderTie.OccurredAt = tieTime
	if err := consumer.Process(ctx, olderTie, handler); err != nil {
		t.Fatalf("older tie Process() unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_tie"); got != "CAPTURED" {
		t.Fatalf("projection status after equal-timestamp out-of-order = %s, want CAPTURED", got)
	}
}

func TestInboxDeadLettersAfterRetriesAndRedrivesAudited(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	tenantID := uniqueTenantID(t)
	seedTenant(t, tenantID)

	consumer, err := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "redrive-test",
		inbox.WithMaxAttempts(2), inbox.WithBackoff(time.Millisecond))
	if err != nil {
		t.Fatalf("NewConsumer() unexpected error = %v", err)
	}
	badEvent := inboxPaymentEvent(t, newKey("evt-dlq"), tenantID, "pay_inbox_dlq", "CAPTURED")
	failing := inbox.HandlerFunc(func(context.Context, inbox.Event) error {
		return errors.New("handler always fails")
	})
	if err := consumer.Process(ctx, badEvent, failing); err != nil {
		t.Fatalf("Process(bad) unexpected error = %v", err)
	}
	dlqID := scalarString(t, `SELECT id FROM platform_dlq WHERE tenant_id = $1 AND event_id = $2`, tenantID, badEvent.ID)
	if dlqID == "" {
		t.Fatal("dlq row was not created")
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_dlq WHERE tenant_id = $1 AND event_id = $2 AND reason <> '' AND attempts = 2`, tenantID, badEvent.ID); got != 1 {
		t.Fatalf("dlq row metadata = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_inbox WHERE consumer = 'redrive-test' AND event_id = $1`, badEvent.ID); got != 0 {
		t.Fatalf("inbox rows after dead letter = %d, want 0", got)
	}

	// The rest of the events keep processing while the dead letter waits.
	goodConsumer, err := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "payment-projection",
		inbox.WithMaxAttempts(2), inbox.WithBackoff(time.Millisecond))
	if err != nil {
		t.Fatalf("NewConsumer(good) unexpected error = %v", err)
	}
	goodEvent := inboxPaymentEvent(t, newKey("evt-good"), tenantID, "pay_inbox_good", "CAPTURED")
	if err := goodConsumer.Process(ctx, goodEvent, inbox.NewPaymentProjectionHandler(pool)); err != nil {
		t.Fatalf("Process(good) unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_good"); got != "CAPTURED" {
		t.Fatalf("projection after good event = %s, want CAPTURED", got)
	}

	// Fix the cause and redrive: the event is processed once and audited.
	audit := inbox.NewIdentityAuditRecorder(identitypostgres.NewAuditRecorder(pool))
	operator, err := inbox.NewOperator(pool, audit, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("NewOperator() unexpected error = %v", err)
	}
	if err := operator.RegisterConsumer("redrive-test", inbox.NewPaymentProjectionHandler(pool), inbox.WithMaxAttempts(2), inbox.WithBackoff(time.Millisecond)); err != nil {
		t.Fatalf("RegisterConsumer() unexpected error = %v", err)
	}
	if err := operator.RedriveDLQ(ctx, dlqID, "operator-1", "handler fixed"); err != nil {
		t.Fatalf("RedriveDLQ() unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, "pay_inbox_dlq"); got != "CAPTURED" {
		t.Fatalf("projection after redrive = %s, want CAPTURED", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_inbox WHERE consumer = 'redrive-test' AND event_id = $1`, badEvent.ID); got != 1 {
		t.Fatalf("inbox rows after redrive = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_dlq WHERE tenant_id = $1 AND id = $2 AND redriven_at IS NOT NULL`, tenantID, dlqID); got != 1 {
		t.Fatalf("dlq row after redrive = %d, want 1", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND resource_id = $2 AND action = 'events.dlq.redriven' AND actor = 'operator-1' AND metadata->>'reason' = 'handler fixed'`, tenantID, dlqID); got != 1 {
		t.Fatalf("redrive audit records = %d, want 1", got)
	}
}

func TestInboxReplayOutboxAuditedAndWebhookDispatcher(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	tenantID := uniqueTenantID(t)
	merchantID := seedTenant(t, tenantID)

	paymentID := "pay_inbox_replay"
	fromID := newKey("evt-replay-a")
	toID := newKey("evt-replay-b")
	for _, item := range []struct {
		id     string
		status string
		at     time.Time
	}{
		{fromID, "AUTHORIZED", time.Now().UTC().Add(-time.Second)},
		{toID, "CAPTURED", time.Now().UTC()},
	} {
		payload := `{"payment_id":"` + paymentID + `","merchant_id":"` + merchantID + `","status":"` + item.status + `","amount":{"minor_units":50000,"currency":"EUR"}}`
		if _, err := pool.Exec(ctx, `
			INSERT INTO platform_outbox (
				id, tenant_id, aggregate_type, aggregate_id, event_type, event_version, payload, created_at
			) VALUES ($1, $2, 'payment', $3, $4, 'v1', $5::jsonb, $6)`,
			item.id, tenantID, paymentID, "payment."+map[string]string{"AUTHORIZED": "authorized", "CAPTURED": "captured"}[item.status]+".v1", payload, item.at); err != nil {
			t.Fatalf("insert outbox event: %v", err)
		}
	}
	if err := execSQLErr(t, `
		INSERT INTO webhooks_endpoints (id, tenant_id, merchant_id, url, event_types, secret_ciphertext, active, created_at)
		VALUES ('whe_replay', $1, $2, 'https://example.test/hook', ARRAY['payment.captured.v1'], $3, true, $4)`,
		tenantID, merchantID, []byte{0}, time.Now().UTC()); err != nil {
		t.Fatalf("insert webhook endpoint: %v", err)
	}

	audit := inbox.NewIdentityAuditRecorder(identitypostgres.NewAuditRecorder(pool))
	operator, err := inbox.NewOperator(pool, audit, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("NewOperator() unexpected error = %v", err)
	}
	if err := operator.RegisterConsumer("payment-projection", inbox.NewPaymentProjectionHandler(pool)); err != nil {
		t.Fatalf("RegisterConsumer(projection) unexpected error = %v", err)
	}
	if err := operator.RegisterConsumer("webhook-dispatcher", inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("RegisterConsumer(webhooks) unexpected error = %v", err)
	}
	report, err := operator.ReplayOutbox(ctx, "payment-projection", fromID, toID, "operator-1", "manual replay")
	if err != nil {
		t.Fatalf("ReplayOutbox() unexpected error = %v", err)
	}
	if report.Scanned != 2 {
		t.Fatalf("replay scanned = %d, want 2", report.Scanned)
	}
	if got := scalarString(t, `SELECT status FROM payment_projection WHERE tenant_id = $1 AND payment_id = $2`, tenantID, paymentID); got != "CAPTURED" {
		t.Fatalf("projection after replay = %s, want CAPTURED", got)
	}
	// Replaying again is deduplicated by the inbox.
	if _, err := operator.ReplayOutbox(ctx, "payment-projection", fromID, toID, "operator-1", "second replay"); err != nil {
		t.Fatalf("second ReplayOutbox() unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM platform_inbox WHERE consumer = 'payment-projection' AND tenant_id = $1`, tenantID); got != 2 {
		t.Fatalf("inbox rows after replay = %d, want 2", got)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND action = 'events.replay' AND actor = 'operator-1'`, tenantID); got != 2 {
		t.Fatalf("replay audit records = %d, want 2", got)
	}

	// The webhook dispatcher creates one pending delivery per subscribed
	// active endpoint and the inbox deduplicates replays.
	webhookConsumer, _ := operator.Consumer("webhook-dispatcher")
	captured := inboxPaymentEvent(t, toID, tenantID, paymentID, "CAPTURED")
	if err := webhookConsumer.Process(ctx, captured, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("webhook Process() unexpected error = %v", err)
	}
	if err := webhookConsumer.Process(ctx, captured, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("webhook duplicate Process() unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = 'whe_replay' AND event_id = $2 AND status = 'PENDING'`, tenantID, toID); got != 1 {
		t.Fatalf("webhook deliveries = %d, want 1", got)
	}
}
