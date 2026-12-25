package integration

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCreatePaymentConcurrentSameKey(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	key := newKey("idem-create")
	body := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-idem-concurrent",
	}

	const concurrency = 100
	requests := make([]requestSpec, concurrency)
	for i := range requests {
		requests[i] = requestSpec{
			method:  http.MethodPost,
			path:    "/v1/payments",
			body:    body,
			headers: map[string]string{"Idempotency-Key": key},
		}
	}
	results := doConcurrently(api, requests)

	var (
		firstBody     []byte
		firstLocation string
		paymentID     string
	)
	for i, result := range results {
		if result.err != nil {
			t.Fatalf("request %d error: %v", i, result.err)
		}
		if result.resp.Status != http.StatusCreated {
			t.Fatalf("request %d status = %d, want 201; body=%s", i, result.resp.Status, result.resp.Body)
		}
		validateResponse(t, http.MethodPost, "/v1/payments", result.resp)
		if firstBody == nil {
			firstBody = append([]byte(nil), result.resp.Body...)
			firstLocation = result.resp.Header.Get("Location")
			paymentID = decodePayment(t, result.resp).ID
			continue
		}
		if !bytes.Equal(result.resp.Body, firstBody) {
			t.Fatalf("request %d body differs from the first response:\n%s\nvs\n%s", i, result.resp.Body, firstBody)
		}
		if loc := result.resp.Header.Get("Location"); loc != firstLocation {
			t.Fatalf("request %d Location = %q, want %q", i, loc, firstLocation)
		}
	}
	if firstLocation != "/v1/payments/"+paymentID {
		t.Fatalf("Location header = %q, want /v1/payments/%s", firstLocation, paymentID)
	}

	if count := countPayments(t, tenantID); count != 1 {
		t.Fatalf("payments persisted = %d, want 1", count)
	}
	if attempts := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1`, tenantID); attempts != 0 {
		t.Fatalf("attempts persisted = %d, want 0", attempts)
	}
	if records := scalarInt(t, `SELECT count(*) FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.create'`, tenantID); records != 1 {
		t.Fatalf("idempotency records = %d, want 1", records)
	}
}

func TestCreatePaymentPayloadMismatchAndMissingKey(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	key := newKey("idem-mismatch")
	body := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-a",
	}
	first := api.doIdempotent(http.MethodPost, "/v1/payments", body, key)
	if first.Status != http.StatusCreated {
		t.Fatalf("first create status = %d, body=%s", first.Status, first.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", first)
	paymentID := decodePayment(t, first).ID

	otherAmount := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 200000, "currency": "EUR"},
		"reference":   "order-a",
	}, key)
	if otherAmount.Status != http.StatusConflict {
		t.Fatalf("same key with different amount status = %d, want 409; body=%s", otherAmount.Status, otherAmount.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", otherAmount)
	problem := decodeProblem(t, otherAmount)
	if problem.Code != "IDEMPOTENCY_KEY_REUSED" || problem.Type != "https://nexo.dev/problems/idempotency-key-reused" {
		t.Fatalf("conflict problem = %+v", problem)
	}
	if ct := otherAmount.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("conflict Content-Type = %q, want application/problem+json", ct)
	}

	otherReference := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-b",
	}, key)
	if otherReference.Status != http.StatusConflict {
		t.Fatalf("same key with different reference status = %d, want 409; body=%s", otherReference.Status, otherReference.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", otherReference)
	if problem := decodeProblem(t, otherReference); problem.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("conflict problem = %+v", problem)
	}
	if count := countPayments(t, tenantID); count != 1 {
		t.Fatalf("payments persisted after conflicts = %d, want 1", count)
	}

	replay := api.doIdempotent(http.MethodPost, "/v1/payments", body, key)
	if replay.Status != http.StatusCreated {
		t.Fatalf("replay status = %d, body=%s", replay.Status, replay.Body)
	}
	if !bytes.Equal(replay.Body, first.Body) {
		t.Fatalf("replay body differs from first response:\n%s\nvs\n%s", replay.Body, first.Body)
	}
	if loc := replay.Header.Get("Location"); loc != "/v1/payments/"+paymentID {
		t.Fatalf("replay Location = %q, want /v1/payments/%s", loc, paymentID)
	}

	missingKey := api.do(http.MethodPost, "/v1/payments", body)
	if missingKey.Status != http.StatusBadRequest {
		t.Fatalf("missing key status = %d, want 400; body=%s", missingKey.Status, missingKey.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", missingKey)
	if problem := decodeProblem(t, missingKey); problem.Code != "VALIDATION_ERROR" {
		t.Fatalf("missing key problem = %+v", problem)
	}

	tooLong := api.doIdempotent(http.MethodPost, "/v1/payments", body, strings.Repeat("k", 256))
	if tooLong.Status != http.StatusBadRequest {
		t.Fatalf("too long key status = %d, want 400; body=%s", tooLong.Status, tooLong.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", tooLong)
	if problem := decodeProblem(t, tooLong); problem.Code != "VALIDATION_ERROR" {
		t.Fatalf("too long key problem = %+v", problem)
	}
	if count := countPayments(t, tenantID); count != 1 {
		t.Fatalf("payments persisted after invalid keys = %d, want 1", count)
	}

	// Keys are scoped by operation: the literal key used for create can be used
	// to authorize the created payment.
	authorize := api.doIdempotent(http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, key)
	if authorize.Status != http.StatusOK {
		t.Fatalf("authorize with the same literal key as create status = %d, body=%s", authorize.Status, authorize.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authorize)
	if payment := decodePayment(t, authorize); payment.Status != "AUTHORIZED" {
		t.Fatalf("authorized payment = %+v", payment)
	}
}

func TestCreatePaymentSameKeyAcrossTenants(t *testing.T) {
	tenantA := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)

	tenantB := uniqueTenantID(t)
	apiB := startAPI(t, tenantB)
	merchantB := seedTenant(t, tenantB)

	key := newKey("shared-key")
	bodyFor := func(merchantID string) map[string]any {
		return map[string]any{
			"merchant_id": merchantID,
			"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
			"reference":   "order-shared",
		}
	}

	resA := apiA.doIdempotent(http.MethodPost, "/v1/payments", bodyFor(merchantA), key)
	if resA.Status != http.StatusCreated {
		t.Fatalf("tenant A create status = %d, body=%s", resA.Status, resA.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", resA)
	payA := decodePayment(t, resA)

	resB := apiB.doIdempotent(http.MethodPost, "/v1/payments", bodyFor(merchantB), key)
	if resB.Status != http.StatusCreated {
		t.Fatalf("tenant B create status = %d, body=%s", resB.Status, resB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", resB)
	payB := decodePayment(t, resB)

	if payA.ID == payB.ID {
		t.Fatalf("tenants share payment id %s", payA.ID)
	}
	if payA.MerchantID != merchantA || payB.MerchantID != merchantB {
		t.Fatalf("payments merchants = %s / %s, want %s / %s", payA.MerchantID, payB.MerchantID, merchantA, merchantB)
	}
	if count := countPayments(t, tenantA); count != 1 {
		t.Fatalf("tenant A payments = %d, want 1", count)
	}
	if count := countPayments(t, tenantB); count != 1 {
		t.Fatalf("tenant B payments = %d, want 1", count)
	}

	replayA := apiA.doIdempotent(http.MethodPost, "/v1/payments", bodyFor(merchantA), key)
	if replayA.Status != http.StatusCreated || !bytes.Equal(replayA.Body, resA.Body) {
		t.Fatalf("tenant A replay = %d %s, want original body %s", replayA.Status, replayA.Body, resA.Body)
	}
	replayB := apiB.doIdempotent(http.MethodPost, "/v1/payments", bodyFor(merchantB), key)
	if replayB.Status != http.StatusCreated || !bytes.Equal(replayB.Body, resB.Body) {
		t.Fatalf("tenant B replay = %d %s, want original body %s", replayB.Status, replayB.Body, resB.Body)
	}
}

func TestAuthorizeConcurrentSameKey(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-auth-concurrent")
	path := "/v1/payments/" + created.ID + "/authorize"
	key := newKey("idem-auth")

	const concurrency = 100
	requests := make([]requestSpec, concurrency)
	for i := range requests {
		requests[i] = requestSpec{
			method:  http.MethodPost,
			path:    path,
			headers: map[string]string{"Idempotency-Key": key},
		}
	}
	results := doConcurrently(api, requests)

	var firstBody []byte
	for i, result := range results {
		if result.err != nil {
			t.Fatalf("request %d error: %v", i, result.err)
		}
		if result.resp.Status != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200; body=%s", i, result.resp.Status, result.resp.Body)
		}
		validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", result.resp)
		if firstBody == nil {
			firstBody = append([]byte(nil), result.resp.Body...)
			payment := decodePayment(t, result.resp)
			if payment.Status != "AUTHORIZED" || payment.Version != 3 {
				t.Fatalf("authorized payment = %+v, want AUTHORIZED/3", payment)
			}
			continue
		}
		if !bytes.Equal(result.resp.Body, firstBody) {
			t.Fatalf("request %d body differs from the first response:\n%s\nvs\n%s", i, result.resp.Body, firstBody)
		}
	}

	attempts := listAttempts(t, api, created.ID)
	if len(attempts) != 1 {
		t.Fatalf("attempts = %d, want 1", len(attempts))
	}
	if attempts[0].Operation != "AUTHORIZE" || attempts[0].Status != "SUCCEEDED" {
		t.Fatalf("attempt = %+v", attempts[0])
	}
	if records := scalarInt(t, `SELECT count(*) FROM payments_idempotency_keys WHERE tenant_id = $1 AND operation = 'payment.authorize'`, tenantID); records != 1 {
		t.Fatalf("idempotency records = %d, want 1", records)
	}
}

func TestAuthorizePayloadMismatchAndReplay(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	p1 := createPayment(t, api, merchantID, 100000, "EUR", "order-auth-1")
	p2 := createPayment(t, api, merchantID, 100000, "EUR", "order-auth-2")
	p3 := createPayment(t, api, merchantID, 100000, "EUR", "order-auth-3")

	key := newKey("idem-auth")
	first := api.doIdempotent(http.MethodPost, "/v1/payments/"+p1.ID+"/authorize", nil, key)
	if first.Status != http.StatusOK {
		t.Fatalf("first authorize status = %d, body=%s", first.Status, first.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", first)

	mismatch := api.doIdempotent(http.MethodPost, "/v1/payments/"+p2.ID+"/authorize", nil, key)
	if mismatch.Status != http.StatusConflict {
		t.Fatalf("same key on another payment status = %d, want 409; body=%s", mismatch.Status, mismatch.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", mismatch)
	if problem := decodeProblem(t, mismatch); problem.Code != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("mismatch problem = %+v", problem)
	}
	if p2Current := decodePayment(t, api.do(http.MethodGet, "/v1/payments/"+p2.ID, nil)); p2Current.Status != "CREATED" {
		t.Fatalf("second payment status = %s, want CREATED", p2Current.Status)
	}
	if attempts := listAttempts(t, api, p2.ID); len(attempts) != 0 {
		t.Fatalf("attempts for second payment = %d, want 0", len(attempts))
	}

	replay := api.doIdempotent(http.MethodPost, "/v1/payments/"+p1.ID+"/authorize", nil, key)
	if replay.Status != http.StatusOK {
		t.Fatalf("replay status = %d, body=%s", replay.Status, replay.Body)
	}
	if !bytes.Equal(replay.Body, first.Body) {
		t.Fatalf("replay body differs from first response:\n%s\nvs\n%s", replay.Body, first.Body)
	}
	if attempts := listAttempts(t, api, p1.ID); len(attempts) != 1 {
		t.Fatalf("attempts for first payment = %d, want 1", len(attempts))
	}

	missingKey := api.do(http.MethodPost, "/v1/payments/"+p3.ID+"/authorize", nil)
	if missingKey.Status != http.StatusBadRequest {
		t.Fatalf("authorize without key status = %d, want 400; body=%s", missingKey.Status, missingKey.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", missingKey)
	if problem := decodeProblem(t, missingKey); problem.Code != "VALIDATION_ERROR" {
		t.Fatalf("missing key problem = %+v", problem)
	}
	if p3Current := decodePayment(t, api.do(http.MethodGet, "/v1/payments/"+p3.ID, nil)); p3Current.Status != "CREATED" {
		t.Fatalf("third payment status = %s, want CREATED", p3Current.Status)
	}
	if attempts := listAttempts(t, api, p3.ID); len(attempts) != 0 {
		t.Fatalf("attempts for third payment = %d, want 0", len(attempts))
	}

	// A rejected operation rolls back its idempotency reservation, so the key
	// can be used again for a valid operation.
	key2 := newKey("idem-reuse")
	rejected := api.doIdempotent(http.MethodPost, "/v1/payments/"+p1.ID+"/authorize", nil, key2)
	if rejected.Status != http.StatusConflict {
		t.Fatalf("authorize already authorized payment status = %d, want 409; body=%s", rejected.Status, rejected.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", rejected)
	if problem := decodeProblem(t, rejected); problem.Code != "STATE_CONFLICT" {
		t.Fatalf("rejected problem = %+v", problem)
	}
	reused := api.doIdempotent(http.MethodPost, "/v1/payments/"+p3.ID+"/authorize", nil, key2)
	if reused.Status != http.StatusOK {
		t.Fatalf("reuse of rolled back key status = %d, want 200; body=%s", reused.Status, reused.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", reused)
	if payment := decodePayment(t, reused); payment.Status != "AUTHORIZED" {
		t.Fatalf("payment after reused key = %+v", payment)
	}
}

func TestIdempotencyReplaySurvivesAPIRestart(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api1 := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	createKey := newKey("restart-create")
	createBody := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-restart",
	}
	createResp := api1.doIdempotent(http.MethodPost, "/v1/payments", createBody, createKey)
	if createResp.Status != http.StatusCreated {
		t.Fatalf("create status = %d, body=%s", createResp.Status, createResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", createResp)
	paymentID := decodePayment(t, createResp).ID

	authKey := newKey("restart-auth")
	authResp := api1.doIdempotent(http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, authKey)
	if authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", authResp.Status, authResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authResp)

	api1.stop()
	api2 := startAPI(t, tenantID)

	replayCreate := api2.doIdempotent(http.MethodPost, "/v1/payments", createBody, createKey)
	if replayCreate.Status != http.StatusCreated {
		t.Fatalf("replay create after restart status = %d, body=%s", replayCreate.Status, replayCreate.Body)
	}
	if !bytes.Equal(replayCreate.Body, createResp.Body) {
		t.Fatalf("replay create body differs after restart:\n%s\nvs\n%s", replayCreate.Body, createResp.Body)
	}
	if loc := replayCreate.Header.Get("Location"); loc != "/v1/payments/"+paymentID {
		t.Fatalf("replay create Location = %q", loc)
	}

	replayAuth := api2.doIdempotent(http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, authKey)
	if replayAuth.Status != http.StatusOK {
		t.Fatalf("replay authorize after restart status = %d, body=%s", replayAuth.Status, replayAuth.Body)
	}
	if !bytes.Equal(replayAuth.Body, authResp.Body) {
		t.Fatalf("replay authorize body differs after restart:\n%s\nvs\n%s", replayAuth.Body, authResp.Body)
	}

	if count := countPayments(t, tenantID); count != 1 {
		t.Fatalf("payments persisted after restart = %d, want 1", count)
	}
	if attempts := listAttempts(t, api2, paymentID); len(attempts) != 1 {
		t.Fatalf("attempts after restart = %d, want 1", len(attempts))
	}
}

func TestAuthorizeInProgressReturns202ThenReplay(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_STUB_AUTHORIZE_DELAY_MS=1500",
		"NEXO_IDEMPOTENCY_WAIT_TIMEOUT_MS=150",
	)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-inflight")
	authPath := "/v1/payments/" + created.ID + "/authorize"
	key := newKey("idem-inflight")

	originalCh := make(chan concurrentResult, 1)
	go func() {
		results := doConcurrently(api, []requestSpec{{
			method:  http.MethodPost,
			path:    authPath,
			headers: map[string]string{"Idempotency-Key": key},
		}})
		originalCh <- results[0]
	}()

	deadline := time.Now().Add(3 * time.Second)
	processing := false
	for time.Now().Before(deadline) {
		resp := api.do(http.MethodGet, "/v1/payments/"+created.ID, nil)
		if resp.Status == http.StatusOK && decodePayment(t, resp).Status == "PROCESSING" {
			processing = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !processing {
		t.Fatal("payment never reached PROCESSING while the provider was delayed")
	}

	duplicate := api.doIdempotent(http.MethodPost, authPath, nil, key)
	if duplicate.Status != http.StatusAccepted {
		t.Fatalf("in-progress duplicate status = %d, want 202; body=%s", duplicate.Status, duplicate.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", duplicate)
	duplicatePayment := decodePayment(t, duplicate)
	if duplicatePayment.ID != created.ID || (duplicatePayment.Status != "PROCESSING" && duplicatePayment.Status != "UNKNOWN") {
		t.Fatalf("in-progress duplicate payment = %+v, want PROCESSING or UNKNOWN for %s", duplicatePayment, created.ID)
	}

	var original concurrentResult
	select {
	case original = <-originalCh:
	case <-time.After(10 * time.Second):
		t.Fatal("original authorize request did not finish in time")
	}
	if original.err != nil {
		t.Fatalf("original authorize error: %v", original.err)
	}
	if original.resp.Status != http.StatusOK {
		t.Fatalf("original authorize status = %d, want 200; body=%s", original.resp.Status, original.resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", original.resp)
	if payment := decodePayment(t, original.resp); payment.Status != "AUTHORIZED" {
		t.Fatalf("original authorize payment = %+v, want AUTHORIZED", payment)
	}

	replay := api.doIdempotent(http.MethodPost, authPath, nil, key)
	if replay.Status != http.StatusOK {
		t.Fatalf("replay after completion status = %d, want 200; body=%s", replay.Status, replay.Body)
	}
	if !bytes.Equal(replay.Body, original.resp.Body) {
		t.Fatalf("replay body differs from original response:\n%s\nvs\n%s", replay.Body, original.resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", replay)

	attempts := listAttempts(t, api, created.ID)
	if len(attempts) != 1 {
		t.Fatalf("attempts = %d, want 1", len(attempts))
	}
}

func TestOpenAPIIdempotencyHeaderDocumented(t *testing.T) {
	for _, path := range []string{"/v1/payments", "/v1/payments/{id}/authorize"} {
		item := openAPIDoc.Paths.Find(path)
		if item == nil || item.Post == nil {
			t.Fatalf("openapi: POST %s is missing", path)
		}
		found := false
		for _, paramRef := range item.Post.Parameters {
			if paramRef.Value == nil {
				continue
			}
			if paramRef.Value.Name == "Idempotency-Key" && paramRef.Value.In == "header" {
				found = true
				if !paramRef.Value.Required {
					t.Fatalf("openapi: Idempotency-Key header on POST %s must be required", path)
				}
			}
		}
		if !found {
			t.Fatalf("openapi: POST %s does not document the Idempotency-Key header", path)
		}
	}
}
