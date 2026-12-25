package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestHealthAndReadiness(t *testing.T) {
	api := startAPI(t, uniqueTenantID(t))

	health := api.doNoAuth(http.MethodGet, "/healthz", nil)
	if health.Status != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, body=%s", health.Status, health.Body)
	}
	validateResponse(t, http.MethodGet, "/healthz", health)

	ready := api.doNoAuth(http.MethodGet, "/readyz", nil)
	if ready.Status != http.StatusOK {
		t.Fatalf("GET /readyz status = %d, body=%s", ready.Status, ready.Body)
	}
	validateResponse(t, http.MethodGet, "/readyz", ready)
}

func TestPaymentLifecycle(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	createResp := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 100000, "currency": "EUR"},
		"reference":   "order-123",
	}, newKey("create"))
	if createResp.Status != http.StatusCreated {
		t.Fatalf("create payment status = %d, body=%s", createResp.Status, createResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", createResp)
	if loc := createResp.Header.Get("Location"); loc != "/v1/payments/"+decodePayment(t, createResp).ID {
		t.Fatalf("Location header = %q", loc)
	}

	created := decodePayment(t, createResp)
	if created.Status != "CREATED" || created.Version != 1 {
		t.Fatalf("created status/version = %s/%d, want CREATED/1", created.Status, created.Version)
	}
	if created.MerchantID != merchantID || created.Reference != "order-123" {
		t.Fatalf("created payment = %+v", created)
	}
	if created.Amount.MinorUnits != 100000 || created.Amount.Currency != "EUR" {
		t.Fatalf("created amount = %+v", created.Amount)
	}
	if created.CapturedAmount.MinorUnits != 0 || created.RefundedAmount.MinorUnits != 0 {
		t.Fatalf("created captured/refunded = %+v/%+v, want zero", created.CapturedAmount, created.RefundedAmount)
	}
	if created.CreatedAt.Location() != time.UTC || created.UpdatedAt.Location() != time.UTC {
		t.Fatalf("timestamps are not UTC: %v, %v", created.CreatedAt, created.UpdatedAt)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+created.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d, body=%s", getResp.Status, getResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", getResp)
	got := decodePayment(t, getResp)
	if got.ID != created.ID || got.Status != "CREATED" || got.Version != 1 {
		t.Fatalf("get payment = %+v", got)
	}

	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth"))
	if authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", authResp.Status, authResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authResp)
	authorized := decodePayment(t, authResp)
	if authorized.Status != "AUTHORIZED" || authorized.Version != 3 {
		t.Fatalf("authorized status/version = %s/%d, want AUTHORIZED/3", authorized.Status, authorized.Version)
	}
	if authorized.Amount.MinorUnits != 100000 {
		t.Fatalf("authorized amount = %+v", authorized.Amount)
	}

	attemptsResp := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/attempts", nil)
	if attemptsResp.Status != http.StatusOK {
		t.Fatalf("attempts status = %d, body=%s", attemptsResp.Status, attemptsResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", attemptsResp)
	page := decodeAttemptsPage(t, attemptsResp)
	if len(page.Data) != 1 {
		t.Fatalf("attempts = %d, want 1", len(page.Data))
	}
	attempt := page.Data[0]
	if attempt.Status != "SUCCEEDED" || attempt.Operation != "AUTHORIZE" || attempt.ProviderID != "stub" {
		t.Fatalf("attempt = %+v", attempt)
	}
	if !strings.HasPrefix(attempt.ProviderReference, "stub_") {
		t.Fatalf("attempt provider reference = %q, want stub_ prefix", attempt.ProviderReference)
	}

	conflict := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-conflict"))
	if conflict.Status != http.StatusConflict {
		t.Fatalf("second authorize status = %d, want 409; body=%s", conflict.Status, conflict.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", conflict)
	if ct := conflict.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("conflict Content-Type = %q, want application/problem+json", ct)
	}
	problem := decodeProblem(t, conflict)
	if problem.Code != "STATE_CONFLICT" || problem.Status != http.StatusConflict || problem.Type == "" {
		t.Fatalf("conflict problem = %+v", problem)
	}

	missing := api.do(http.MethodGet, "/v1/payments/pay_missing", nil)
	if missing.Status != http.StatusNotFound {
		t.Fatalf("missing payment status = %d, want 404", missing.Status)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", missing)
	if p := decodeProblem(t, missing); p.Code != "NOT_FOUND" {
		t.Fatalf("missing payment problem = %+v", p)
	}
}

func TestCreatePaymentValidation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	tests := []struct {
		name       string
		body       any
		wantStatus int
		wantCode   string
	}{
		{
			name:       "zero amount",
			body:       map[string]any{"merchant_id": merchantID, "amount": map[string]any{"minor_units": 0, "currency": "EUR"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "VALIDATION_ERROR",
		},
		{
			name:       "negative amount",
			body:       map[string]any{"merchant_id": merchantID, "amount": map[string]any{"minor_units": -5, "currency": "EUR"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "VALIDATION_ERROR",
		},
		{
			name:       "unknown currency",
			body:       map[string]any{"merchant_id": merchantID, "amount": map[string]any{"minor_units": 100, "currency": "XYZ"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "VALIDATION_ERROR",
		},
		{
			name:       "decimal minor units",
			body:       `{"merchant_id":"` + merchantID + `","amount":{"minor_units":100.5,"currency":"EUR"}}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
		},
		{
			name:       "unknown merchant",
			body:       map[string]any{"merchant_id": "mer_missing", "amount": map[string]any{"minor_units": 100, "currency": "EUR"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "VALIDATION_ERROR",
		},
		{
			name:       "missing merchant",
			body:       map[string]any{"amount": map[string]any{"minor_units": 100, "currency": "EUR"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "VALIDATION_ERROR",
		},
		{
			name:       "unknown field",
			body:       map[string]any{"merchant_id": merchantID, "amount": map[string]any{"minor_units": 100, "currency": "EUR"}, "extra": true},
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
		},
		{
			name:       "malformed json",
			body:       `{"merchant_id":`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := api.doIdempotent(http.MethodPost, "/v1/payments", tt.body, newKey("validation"))
			if resp.Status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", resp.Status, tt.wantStatus, resp.Body)
			}
			validateResponse(t, http.MethodPost, "/v1/payments", resp)
			if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			problem := decodeProblem(t, resp)
			if problem.Code != tt.wantCode || problem.Status != tt.wantStatus || problem.Type == "" {
				t.Fatalf("problem = %+v, want code %s", problem, tt.wantCode)
			}
		})
	}

	if count := countPayments(t, tenantID); count != 0 {
		t.Fatalf("payments persisted = %d, want 0", count)
	}
}

func TestAuthorizationDeclined(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_STUB_AUTHORIZE_OUTCOME=FAILED",
		"NEXO_STUB_FAILURE_CLASS=DECLINED",
	)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-declined")

	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-declined"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, want 200; body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", resp)
	payment := decodePayment(t, resp)
	if payment.Status != "FAILED" || payment.Version != 3 {
		t.Fatalf("payment status/version = %s/%d, want FAILED/3", payment.Status, payment.Version)
	}

	attemptsResp := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/attempts", nil)
	if attemptsResp.Status != http.StatusOK {
		t.Fatalf("attempts status = %d, body=%s", attemptsResp.Status, attemptsResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", attemptsResp)
	page := decodeAttemptsPage(t, attemptsResp)
	if len(page.Data) != 1 {
		t.Fatalf("attempts = %d, want 1", len(page.Data))
	}
	attempt := page.Data[0]
	if attempt.Status != "FAILED" || attempt.FailureClass != "DECLINED" || attempt.ProviderReference != "" {
		t.Fatalf("attempt = %+v", attempt)
	}
}

func TestAuthorizationUnknownOutcome(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID, "NEXO_STUB_AUTHORIZE_OUTCOME=UNKNOWN")
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-unknown")

	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-unknown"))
	if resp.Status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202; body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", resp)
	payment := decodePayment(t, resp)
	if payment.Status != "UNKNOWN" || payment.Version != 3 {
		t.Fatalf("payment status/version = %s/%d, want UNKNOWN/3", payment.Status, payment.Version)
	}

	attemptsResp := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/attempts", nil)
	if attemptsResp.Status != http.StatusOK {
		t.Fatalf("attempts status = %d, body=%s", attemptsResp.Status, attemptsResp.Body)
	}
	page := decodeAttemptsPage(t, attemptsResp)
	if len(page.Data) != 1 {
		t.Fatalf("attempts = %d, want 1", len(page.Data))
	}
	attempt := page.Data[0]
	if attempt.Status != "UNKNOWN" || attempt.FailureClass != "UNKNOWN_OUTCOME" {
		t.Fatalf("attempt = %+v", attempt)
	}

	second := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-second"))
	if second.Status != http.StatusConflict {
		t.Fatalf("second authorize on UNKNOWN status = %d, want 409; body=%s", second.Status, second.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", second)
}

func TestAttemptsPagination(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-pagination")

	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-pagination"))
	if authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", authResp.Status, authResp.Body)
	}

	base := time.Now().UTC().Add(time.Minute)
	insertAttempt(t, tenantID, created.ID, "att_extra_1", base)
	insertAttempt(t, tenantID, created.ID, "att_extra_2", base.Add(time.Second))

	var seen []string
	cursor := ""
	for page := 0; page < 3; page++ {
		path := "/v1/payments/" + created.ID + "/attempts?limit=1"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		resp := api.do(http.MethodGet, path, nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("attempts page %d status = %d, body=%s", page, resp.Status, resp.Body)
		}
		validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", resp)
		pageData := decodeAttemptsPage(t, resp)
		if len(pageData.Data) != 1 {
			t.Fatalf("attempts page %d len = %d, want 1", page, len(pageData.Data))
		}
		seen = append(seen, pageData.Data[0].ID)
		cursor = pageData.NextCursor
		if page < 2 && cursor == "" {
			t.Fatalf("attempts page %d has no next_cursor", page)
		}
		if page == 2 && cursor != "" {
			t.Fatalf("last attempts page returned cursor %q", cursor)
		}
	}
	if len(seen) != 3 || seen[1] != "att_extra_1" || seen[2] != "att_extra_2" {
		t.Fatalf("attempts order = %v", seen)
	}

	invalidCursor := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/attempts?cursor=not-a-cursor", nil)
	if invalidCursor.Status != http.StatusBadRequest {
		t.Fatalf("invalid cursor status = %d, want 400; body=%s", invalidCursor.Status, invalidCursor.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", invalidCursor)

	invalidLimit := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/attempts?limit=abc", nil)
	if invalidLimit.Status != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d, want 400; body=%s", invalidLimit.Status, invalidLimit.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", invalidLimit)

	missing := api.do(http.MethodGet, "/v1/payments/pay_missing/attempts", nil)
	if missing.Status != http.StatusNotFound {
		t.Fatalf("missing payment attempts status = %d, want 404; body=%s", missing.Status, missing.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", missing)
}

func TestDevAuth(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	body := map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": 1000, "currency": "EUR"},
	}

	noAuth := api.doNoAuth(http.MethodPost, "/v1/payments", body)
	if noAuth.Status != http.StatusUnauthorized {
		t.Fatalf("no auth status = %d, want 401; body=%s", noAuth.Status, noAuth.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", noAuth)
	if problem := decodeProblem(t, noAuth); problem.Code != "UNAUTHORIZED" {
		t.Fatalf("no auth problem = %+v", problem)
	}

	badToken := api.doWithToken(http.MethodPost, "/v1/payments", body, "wrong-token")
	if badToken.Status != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401; body=%s", badToken.Status, badToken.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", badToken)

	if count := countPayments(t, tenantID); count != 0 {
		t.Fatalf("payments persisted after unauthenticated calls = %d, want 0", count)
	}
}

func TestTenantIsolation(t *testing.T) {
	tenantA := uniqueTenantID(t)
	apiA := startAPI(t, tenantA)
	merchantA := seedTenant(t, tenantA)
	paymentA := createPayment(t, apiA, merchantA, 100000, "EUR", "order-a")

	tenantB := uniqueTenantID(t)
	apiB := startAPI(t, tenantB)
	merchantB := seedTenant(t, tenantB)
	paymentB := createPayment(t, apiB, merchantB, 200000, "EUR", "order-b")

	readB := apiA.do(http.MethodGet, "/v1/payments/"+paymentB.ID, nil)
	if readB.Status != http.StatusNotFound {
		t.Fatalf("tenant A reading tenant B payment status = %d, want 404; body=%s", readB.Status, readB.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", readB)

	attemptsB := apiA.do(http.MethodGet, "/v1/payments/"+paymentB.ID+"/attempts", nil)
	if attemptsB.Status != http.StatusNotFound {
		t.Fatalf("tenant A listing tenant B attempts status = %d, want 404; body=%s", attemptsB.Status, attemptsB.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", attemptsB)

	authorizeB := apiA.doIdempotent(http.MethodPost, "/v1/payments/"+paymentB.ID+"/authorize", nil, newKey("auth-tenant"))
	if authorizeB.Status != http.StatusNotFound {
		t.Fatalf("tenant A authorizing tenant B payment status = %d, want 404; body=%s", authorizeB.Status, authorizeB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authorizeB)

	captureB := apiA.do(http.MethodPost, "/v1/payments/"+paymentB.ID+"/capture", nil)
	if captureB.Status != http.StatusNotFound {
		t.Fatalf("tenant A capturing tenant B payment status = %d, want 404; body=%s", captureB.Status, captureB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureB)

	cancelB := apiA.do(http.MethodPost, "/v1/payments/"+paymentB.ID+"/cancel", nil)
	if cancelB.Status != http.StatusNotFound {
		t.Fatalf("tenant A canceling tenant B payment status = %d, want 404; body=%s", cancelB.Status, cancelB.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelB)

	readA := apiA.do(http.MethodGet, "/v1/payments/"+paymentA.ID, nil)
	if readA.Status != http.StatusOK {
		t.Fatalf("tenant A reading own payment status = %d, want 200; body=%s", readA.Status, readA.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", readA)
}

func TestOpenAPIContractDocumentsPhaseRoutes(t *testing.T) {
	expected := map[string][]string{
		"/healthz":                    {"get"},
		"/readyz":                     {"get"},
		"/v1/payments":                {"post"},
		"/v1/payments/{id}":           {"get"},
		"/v1/payments/{id}/authorize": {"post"},
		"/v1/payments/{id}/capture":   {"post"},
		"/v1/payments/{id}/cancel":    {"post"},
		"/v1/payments/{id}/attempts":  {"get"},
	}
	for path, methods := range expected {
		pathItem := openAPIDoc.Paths.Find(path)
		if pathItem == nil {
			t.Fatalf("openapi: path %s is missing", path)
		}
		for _, method := range methods {
			var op *openapi3.Operation
			switch method {
			case "get":
				op = pathItem.Get
			case "post":
				op = pathItem.Post
			}
			if op == nil {
				t.Fatalf("openapi: %s %s is missing", method, path)
			}
		}
	}
}
