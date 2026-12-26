package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	"github.com/ricardober93/nexo/internal/platform/clock"
	"github.com/ricardober93/nexo/internal/platform/idgen"
	"github.com/ricardober93/nexo/internal/platform/inbox"
	platformpostgres "github.com/ricardober93/nexo/internal/platform/postgres"
	webhookcrypto "github.com/ricardober93/nexo/internal/webhooks/adapters/crypto"
	webhookclient "github.com/ricardober93/nexo/internal/webhooks/adapters/httpclient"
	webhookpostgres "github.com/ricardober93/nexo/internal/webhooks/adapters/postgres"
	webhookapplication "github.com/ricardober93/nexo/internal/webhooks/application"
	webhookdomain "github.com/ricardober93/nexo/internal/webhooks/domain"
)

func newWebhookServiceForTest(t *testing.T, pool *pgxpool.Pool, allowPrivate bool, maxAttempts int) *webhookapplication.WebhookService {
	t.Helper()
	cipher, err := webhookcrypto.NewAESGCM([]byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatalf("NewAESGCM() unexpected error = %v", err)
	}
	svc, err := webhookapplication.NewWebhookService(webhookapplication.Dependencies{
		Endpoints: webhookpostgres.NewRepository(pool), Deliveries: webhookpostgres.NewRepository(pool),
		Cipher: cipher, Resolver: webhookclient.NetResolver{}, Dispatcher: webhookclient.New(),
		UnitOfWork: platformpostgres.NewUnitOfWork(pool), Clock: clock.System{}, IDs: idgen.UUIDv7{},
		AllowPrivate: allowPrivate, MaxAttempts: maxAttempts, BaseBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWebhookService() unexpected error = %v", err)
	}
	return svc
}

func TestWebhookDeliverySignsRetriesAndDeadLetters(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	tenantID := uniqueTenantID(t)
	merchantID := seedTenant(t, tenantID)

	var (
		mu        sync.Mutex
		calls     int
		eventIDs  []string
		body      []byte
		timestamp int64
		signature string
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		eventIDs = append(eventIDs, r.Header.Get("Nexo-Event-Id"))
		if calls <= 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		raw := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(raw)
		body = raw
		timestamp, _ = strconv.ParseInt(r.Header.Get("Nexo-Timestamp"), 10, 64)
		signature = r.Header.Get("Nexo-Signature")
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	svc := newWebhookServiceForTest(t, pool, true, 5)
	endpoint, secret, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: receiver.URL + "/hook", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint() unexpected error = %v", err)
	}
	eventPayload := json.RawMessage(`{"payment_id":"pay_wh","status":"CAPTURED"}`)
	event := inbox.Event{
		ID: "evt_wh_" + tenantID, TenantID: tenantID, AggregateType: "payment", AggregateID: "pay_wh",
		Type: "payment.captured.v1", Version: "v1", Payload: eventPayload, OccurredAt: time.Now().UTC(), Topic: "nexo.payment.captured.v1",
	}
	consumer, _ := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "webhook-dispatcher")
	if err := consumer.Process(ctx, event, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("dispatch event unexpected error = %v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := svc.DispatchPending(ctx, 10); err != nil {
			t.Fatalf("DispatchPending() unexpected error = %v", err)
		}
		if scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, endpoint.ID, event.ID) == "DELIVERED" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, endpoint.ID, event.ID); got != "DELIVERED" {
		t.Fatalf("delivery status = %s, want DELIVERED", got)
	}
	if got := scalarInt(t, `SELECT attempts FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, endpoint.ID, event.ID); got != 4 {
		t.Fatalf("delivery attempts = %d, want 4", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range eventIDs {
		if id != event.ID {
			t.Fatalf("delivered event id = %q, want %s", id, event.ID)
		}
	}
	parts := strings.Split(signature, ",")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "t=") || !strings.HasPrefix(parts[1], "v1=") {
		t.Fatalf("signature header = %q", signature)
	}
	sig := webhookdomain.Signature{Timestamp: timestamp, V1: strings.TrimPrefix(parts[1], "v1=")}
	if err := webhookdomain.Verify([]byte(secret), timestamp, body, sig, time.Unix(timestamp, 0), time.Minute); err != nil {
		t.Fatalf("Verify() delivered signature error = %v", err)
	}

	// Always failing receiver reaches DEAD after maxAttempts.
	deadReceiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer deadReceiver.Close()
	deadEndpoint, _, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: deadReceiver.URL + "/dead", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint(dead) unexpected error = %v", err)
	}
	deadEvent := event
	deadEvent.ID = "evt_wh_dead_" + tenantID
	if err := consumer.Process(ctx, deadEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("dispatch dead event unexpected error = %v", err)
	}
	deadSvc := newWebhookServiceForTest(t, pool, true, 2)
	for i := 0; i < 6; i++ {
		if _, err := deadSvc.DispatchPending(ctx, 10); err != nil {
			t.Fatalf("DispatchPending(dead) unexpected error = %v", err)
		}
		if scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, deadEndpoint.ID, deadEvent.ID) == "DEAD" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, deadEndpoint.ID, deadEvent.ID); got != "DEAD" {
		t.Fatalf("dead delivery status = %s, want DEAD", got)
	}
	if got := scalarInt(t, `SELECT attempts FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, deadEndpoint.ID, deadEvent.ID); got != 2 {
		t.Fatalf("dead attempts = %d, want 2", got)
	}

	// SSRF: private targets are rejected when allowPrivate is false.
	strictSvc := newWebhookServiceForTest(t, pool, false, 5)
	if _, _, err := strictSvc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: "https://127.0.0.1/hook", EventTypes: []string{"payment.captured.v1"},
	}); !errors.Is(err, webhookapplication.ErrDestination) {
		t.Fatalf("RegisterEndpoint(private) error = %v, want ErrDestination", err)
	}
	_ = identitypostgres.NewAuditRecorder
}
