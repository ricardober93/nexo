package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
	webhookidentity "github.com/ricardober93/nexo/internal/webhooks/adapters/identity"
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
		Audit:      webhookidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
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
	eventPayload := json.RawMessage(`{"payment_id":"pay_wh","merchant_id":"` + merchantID + `","status":"CAPTURED"}`)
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

type mutableResolver struct {
	mu  sync.Mutex
	ips map[string][]netip.Addr
}

func (r *mutableResolver) LookupIPAddr(_ context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ips[host], nil
}

func (r *mutableResolver) set(host string, ip netip.Addr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ips[host] = []netip.Addr{ip}
}

func TestWebhookReplayAuditAndHardening(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	tenantID := uniqueTenantID(t)
	merchantID := seedTenant(t, tenantID)

	fail := true
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()
	svc := newWebhookServiceForTest(t, pool, true, 1)
	endpoint, _, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: receiver.URL + "/hook", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint() unexpected error = %v", err)
	}
	event := inbox.Event{ID: "evt_replay_" + tenantID, TenantID: tenantID, AggregateType: "payment", AggregateID: "pay_replay",
		Type: "payment.captured.v1", Version: "v1", Payload: []byte(`{"payment_id":"pay_replay","merchant_id":"` + merchantID + `","status":"CAPTURED"}`), OccurredAt: time.Now().UTC(), Topic: "nexo.payment.captured.v1"}
	consumer, _ := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "webhook-dispatcher")
	if err := consumer.Process(ctx, event, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process() unexpected error = %v", err)
	}
	metricsText, err := svc.MetricsText(ctx)
	if err != nil {
		t.Fatalf("MetricsText() unexpected error = %v", err)
	}
	if !strings.Contains(metricsText, `nexo_webhook_deliveries_pending{endpoint_id="`+endpoint.ID+`"} 1`) {
		t.Fatalf("metrics pending missing: %s", metricsText)
	}
	if _, err := svc.DispatchPending(ctx, 10); err != nil {
		t.Fatalf("DispatchPending() unexpected error = %v", err)
	}
	metricsText, _ = svc.MetricsText(ctx)
	if !strings.Contains(metricsText, `nexo_webhook_deliveries_dead{endpoint_id="`+endpoint.ID+`"} 1`) {
		t.Fatalf("metrics dead missing: %s", metricsText)
	}
	deliveryID := scalarString(t, `SELECT id FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, endpoint.ID, event.ID)
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND id = $2`, tenantID, deliveryID); got != "DEAD" {
		t.Fatalf("delivery status = %s, want DEAD", got)
	}
	replayed, err := svc.ReplayDelivery(ctx, tenantID, deliveryID, "operator-1", "receiver fixed")
	if err != nil {
		t.Fatalf("ReplayDelivery() unexpected error = %v", err)
	}
	if replayed.Status != webhookdomain.DeliveryPending || replayed.Attempts != 0 || replayed.EventID != event.ID {
		t.Fatalf("replayed delivery = %+v", replayed)
	}
	if got := scalarInt(t, `SELECT count(*) FROM identity_audit_records WHERE tenant_id = $1 AND resource_id = $2 AND action = 'webhooks.delivery.replayed' AND actor = 'operator-1' AND metadata->>'reason' = 'receiver fixed'`, tenantID, deliveryID); got != 1 {
		t.Fatalf("replay audit records = %d, want 1", got)
	}
	fail = false
	if _, err := svc.DispatchPending(ctx, 10); err != nil {
		t.Fatalf("DispatchPending(replayed) unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND id = $2`, tenantID, deliveryID); got != "DELIVERED" {
		t.Fatalf("delivery status after replay dispatch = %s, want DELIVERED", got)
	}

	// Response larger than the configured limit fails without accepting it.
	bigReceiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("x", 70_000)))
	}))
	defer bigReceiver.Close()
	bigEndpoint, _, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: bigReceiver.URL + "/big", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint(big) unexpected error = %v", err)
	}
	bigEvent := event
	bigEvent.ID = "evt_big_" + tenantID
	if err := consumer.Process(ctx, bigEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process(big) unexpected error = %v", err)
	}
	if _, err := svc.DispatchPending(ctx, 10); err != nil {
		t.Fatalf("DispatchPending(big) unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT last_error FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, bigEndpoint.ID, bigEvent.ID); !strings.Contains(got, "exceeds") {
		t.Fatalf("big response last_error = %q, want exceeds limit", got)
	}

	// DNS rebinding: public at registration, private at dispatch is rejected.
	resolver := &mutableResolver{ips: map[string][]netip.Addr{"rebind.test": {netip.MustParseAddr("93.184.216.34")}}}
	cipher, _ := webhookcrypto.NewAESGCM([]byte("01234567890123456789012345678901"))
	rebindSvc, err := webhookapplication.NewWebhookService(webhookapplication.Dependencies{
		Endpoints: webhookpostgres.NewRepository(pool), Deliveries: webhookpostgres.NewRepository(pool),
		Cipher: cipher, Resolver: resolver, Dispatcher: webhookclient.New(),
		Audit:      webhookidentity.NewAuditRecorder(identitypostgres.NewAuditRecorder(pool)),
		UnitOfWork: platformpostgres.NewUnitOfWork(pool), Clock: clock.System{}, IDs: idgen.UUIDv7{},
		AllowPrivate: false, MaxAttempts: 5, BaseBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWebhookService(rebind) unexpected error = %v", err)
	}
	rebindEndpoint, _, err := rebindSvc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: "https://rebind.test/hook", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint(rebind) unexpected error = %v", err)
	}
	resolver.set("rebind.test", netip.MustParseAddr("10.0.0.5"))
	rebindEvent := event
	rebindEvent.ID = "evt_rebind_" + tenantID
	if err := consumer.Process(ctx, rebindEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process(rebind) unexpected error = %v", err)
	}
	if _, err := rebindSvc.DispatchPending(ctx, 10); err != nil {
		t.Fatalf("DispatchPending(rebind) unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT last_error FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, rebindEndpoint.ID, rebindEvent.ID); !strings.Contains(got, "not allowed") {
		t.Fatalf("rebind last_error = %q, want not allowed", got)
	}

	// Merchant isolation: an event from another merchant creates no delivery.
	otherMerchantEndpoint, _, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: "mer_other", URL: receiver.URL + "/other", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint(other merchant) unexpected error = %v", err)
	}
	otherMerchantEvent := event
	otherMerchantEvent.ID = "evt_other_" + tenantID
	otherMerchantEvent.Payload = []byte(`{"payment_id":"pay_other","merchant_id":"mer_unrelated","status":"CAPTURED"}`)
	if err := consumer.Process(ctx, otherMerchantEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process(other merchant) unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, otherMerchantEndpoint.ID, otherMerchantEvent.ID); got != 0 {
		t.Fatalf("cross-merchant deliveries = %d, want 0", got)
	}
	missingMerchantEvent := event
	missingMerchantEvent.ID = "evt_missing_merchant_" + tenantID
	missingMerchantEvent.Payload = []byte(`{"payment_id":"pay_no_merchant","status":"CAPTURED"}`)
	if err := consumer.Process(ctx, missingMerchantEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process(missing merchant) unexpected error = %v", err)
	}
	if got := scalarInt(t, `SELECT count(*) FROM webhooks_deliveries WHERE tenant_id = $1 AND event_id = $2`, tenantID, missingMerchantEvent.ID); got != 0 {
		t.Fatalf("missing-merchant deliveries = %d, want 0 (fail closed)", got)
	}

	// Redirects are not followed: a 302 fails the attempt.
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer redirectTarget.Close()
	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL+"/private", http.StatusFound)
	}))
	defer redirectServer.Close()
	redirectEndpoint, _, err := svc.RegisterEndpoint(ctx, webhookapplication.RegisterEndpointCommand{
		TenantID: tenantID, MerchantID: merchantID, URL: redirectServer.URL + "/redirect", EventTypes: []string{"payment.captured.v1"},
	})
	if err != nil {
		t.Fatalf("RegisterEndpoint(redirect) unexpected error = %v", err)
	}
	redirectEvent := event
	redirectEvent.ID = "evt_redirect_" + tenantID
	redirectEvent.Payload = []byte(`{"payment_id":"pay_redirect","merchant_id":"` + merchantID + `","status":"CAPTURED"}`)
	if err := consumer.Process(ctx, redirectEvent, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("Process(redirect) unexpected error = %v", err)
	}
	if _, err := svc.DispatchPending(ctx, 10); err != nil {
		t.Fatalf("DispatchPending(redirect) unexpected error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, redirectEndpoint.ID, redirectEvent.ID); got == "DELIVERED" {
		t.Fatalf("redirect delivery status = %s, want failure", got)
	}
}

func TestWebhookAPIWorkerRestartAndOutboxDelivery(t *testing.T) {
	ensureMigrations(t)
	ctx := context.Background()
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
		"NEXO_WEBHOOK_ALLOW_PRIVATE=true",
	)
	merchantID := seedTenant(t, tenantID)
	tokenResp := api.doNoAuth(http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id": tenantID, "subject": "merchant-operator", "merchant_id": merchantID, "roles": []string{"admin"},
	})
	if tokenResp.Status != http.StatusOK {
		t.Fatalf("mint merchant token status = %d body=%s", tokenResp.Status, tokenResp.Body)
	}
	var tokenPayload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(tokenResp.Body, &tokenPayload); err != nil || tokenPayload.Token == "" {
		t.Fatalf("decode merchant token: %v body=%s", err, tokenResp.Body)
	}

	var (
		mu       sync.Mutex
		requests int
		gotEvent string
		gotBody  []byte
		gotTS    int64
		gotSig   string
	)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		gotEvent = r.Header.Get("Nexo-Event-Id")
		if requests == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gotBody = make([]byte, r.ContentLength)
		_, _ = r.Body.Read(gotBody)
		gotTS, _ = strconv.ParseInt(r.Header.Get("Nexo-Timestamp"), 10, 64)
		gotSig = r.Header.Get("Nexo-Signature")
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	registerResp := api.doRequest(http.MethodPost, "/v1/webhooks/endpoints", map[string]any{
		"url": receiver.URL + "/hook", "event_types": []string{"payment.captured.v1"},
	}, tokenPayload.Token, nil)
	if registerResp.Status != http.StatusCreated {
		t.Fatalf("register endpoint status = %d body=%s", registerResp.Status, registerResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/webhooks/endpoints", registerResp)
	var registered struct {
		Endpoint struct {
			ID string `json:"id"`
		} `json:"endpoint"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(registerResp.Body, &registered); err != nil || registered.Endpoint.ID == "" || registered.Secret == "" {
		t.Fatalf("decode registered endpoint: %v body=%s", err, registerResp.Body)
	}

	payment := capturedPayment(t, api, merchantID, 64000, "order-webhook-api-worker")
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)
	var (
		eventID   string
		eventType string
		payload   []byte
		occurred  time.Time
	)
	if err := pool.QueryRow(ctx, `
		SELECT id, event_type, payload, created_at FROM platform_outbox
		WHERE tenant_id = $1 AND aggregate_id = $2 AND event_type = 'payment.captured.v1'`,
		tenantID, payment.ID).Scan(&eventID, &eventType, &payload, &occurred); err != nil {
		t.Fatalf("load captured outbox event: %v", err)
	}
	consumer, _ := inbox.NewConsumer(pool, platformpostgres.NewUnitOfWork(pool), "webhook-dispatcher")
	if err := consumer.Process(ctx, inbox.Event{
		ID: eventID, TenantID: tenantID, AggregateType: "payment", AggregateID: payment.ID,
		Type: eventType, Version: "v1", Payload: payload, OccurredAt: occurred, Topic: "nexo.payment.captured.v1",
	}, inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		t.Fatalf("dispatch outbox event to webhook consumer: %v", err)
	}

	workerEnv := []string{
		"NEXO_WEBHOOK_ALLOW_PRIVATE=true",
		"NEXO_WEBHOOK_DISPATCH_INTERVAL_MS=50",
		"NEXO_WEBHOOK_BASE_BACKOFF_MS=1000",
		"NEXO_WEBHOOK_MAX_BACKOFF_MS=1000",
		"NEXO_WEBHOOK_MAX_ATTEMPTS=5",
		"NEXO_RECOVERY_INTERVAL_MS=60000",
		"NEXO_RECONCILIATION_INTERVAL_MS=60000",
		"NEXO_DEFAULT_PROVIDER_ID=stub",
	}
	worker := startWorker(t, workerEnv...)
	waitFor(t, 10*time.Second, "first webhook attempt failed", func() bool {
		return scalarInt(t, `SELECT attempts FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, registered.Endpoint.ID, eventID) == 1
	})
	if err := worker.stop(); err != nil {
		t.Fatalf("first worker stop error = %v", err)
	}
	if got := scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, registered.Endpoint.ID, eventID); got != "PENDING" {
		t.Fatalf("delivery status after worker stop = %s, want PENDING", got)
	}

	restarted := startWorker(t, workerEnv...)
	waitFor(t, 10*time.Second, "webhook delivered after worker restart", func() bool {
		return scalarString(t, `SELECT status FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, registered.Endpoint.ID, eventID) == "DELIVERED"
	})
	if got := scalarInt(t, `SELECT attempts FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, registered.Endpoint.ID, eventID); got != 2 {
		t.Fatalf("delivery attempts after restart = %d, want 2", got)
	}
	viewerResp := api.doNoAuth(http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id": tenantID, "subject": "viewer-1", "roles": []string{"viewer"},
	})
	var viewerPayload struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(viewerResp.Body, &viewerPayload)
	replayResp := api.doRequest(http.MethodPost, "/v1/webhooks/deliveries/"+scalarString(t, `SELECT id FROM webhooks_deliveries WHERE tenant_id = $1 AND endpoint_id = $2 AND event_id = $3`, tenantID, registered.Endpoint.ID, eventID)+"/replay", map[string]any{"reason": "viewer"}, viewerPayload.Token, nil)
	if replayResp.Status != http.StatusForbidden {
		t.Fatalf("viewer replay status = %d, want 403 body=%s", replayResp.Status, replayResp.Body)
	}
	metricsResp := api.doNoAuth(http.MethodGet, "/metrics", nil)
	if metricsResp.Status != http.StatusOK || !strings.Contains(string(metricsResp.Body), `nexo_webhook_delivery_attempts_total{status_code="200"}`) || !strings.Contains(string(metricsResp.Body), `nexo_webhook_delivery_latency_seconds_count{status_code="200"}`) {
		t.Fatalf("metrics status = %d body=%s", metricsResp.Status, metricsResp.Body)
	}
	listResp := api.doRequest(http.MethodGet, "/v1/webhooks/deliveries?endpoint_id="+registered.Endpoint.ID, nil, tokenPayload.Token, nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list deliveries status = %d body=%s", listResp.Status, listResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/webhooks/deliveries", listResp)
	mu.Lock()
	if gotEvent != eventID {
		t.Fatalf("delivered event id = %q, want %s", gotEvent, eventID)
	}
	parts := strings.Split(gotSig, ",")
	if len(parts) != 2 {
		t.Fatalf("signature header = %q", gotSig)
	}
	sig := webhookdomain.Signature{Timestamp: gotTS, V1: strings.TrimPrefix(parts[1], "v1=")}
	if err := webhookdomain.Verify([]byte(registered.Secret), gotTS, gotBody, sig, time.Unix(gotTS, 0), time.Minute); err != nil {
		t.Fatalf("delivered signature verification error = %v", err)
	}
	mu.Unlock()
	if err := restarted.stop(); err != nil {
		t.Fatalf("restarted worker stop error = %v", err)
	}
}
