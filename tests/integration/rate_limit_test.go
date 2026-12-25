package integration

import (
	"net/http"
	"strconv"
	"testing"
)

func TestRateLimitPerTenant(t *testing.T) {
	tenantA := uniqueTenantID(t)
	tenantB := uniqueTenantID(t)
	api := startAPI(t, tenantA,
		"NEXO_RATE_LIMIT_REQUESTS=2",
		"NEXO_RATE_LIMIT_WINDOW_MS=60000",
	)
	tokenB := mintDevToken(t, api, tenantB)

	first := api.do(http.MethodGet, "/v1/payments/pay_missing", nil)
	if first.Status != http.StatusNotFound {
		t.Fatalf("first request status = %d, want 404; body=%s", first.Status, first.Body)
	}
	if got := first.Header.Get("X-RateLimit-Limit"); got != "2" {
		t.Fatalf("first X-RateLimit-Limit = %q, want 2", got)
	}
	if got := first.Header.Get("X-RateLimit-Remaining"); got != "1" {
		t.Fatalf("first X-RateLimit-Remaining = %q, want 1", got)
	}
	second := api.do(http.MethodGet, "/v1/payments/pay_missing", nil)
	if second.Status != http.StatusNotFound {
		t.Fatalf("second request status = %d, want 404; body=%s", second.Status, second.Body)
	}

	limited := api.do(http.MethodGet, "/v1/payments/pay_missing", nil)
	if limited.Status != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d, want 429; body=%s", limited.Status, limited.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", limited)
	retryAfter := limited.Header.Get("Retry-After")
	seconds, err := strconv.Atoi(retryAfter)
	if err != nil || seconds < 1 {
		t.Fatalf("Retry-After = %q, want positive integer seconds", retryAfter)
	}
	if got := limited.Header.Get("X-RateLimit-Limit"); got != "2" {
		t.Fatalf("429 X-RateLimit-Limit = %q, want 2", got)
	}
	if got := limited.Header.Get("X-RateLimit-Remaining"); got != "0" {
		t.Fatalf("429 X-RateLimit-Remaining = %q, want 0", got)
	}
	if problem := decodeProblem(t, limited); problem.Code != "RATE_LIMITED" || problem.Status != http.StatusTooManyRequests {
		t.Fatalf("429 problem = %+v", problem)
	}

	// Another tenant in the same process is not affected by tenant A's limit.
	other := api.doWithToken(http.MethodGet, "/v1/payments/pay_missing", nil, tokenB)
	if other.Status != http.StatusNotFound {
		t.Fatalf("tenant B request status = %d, want 404; body=%s", other.Status, other.Body)
	}
	if got := other.Header.Get("X-RateLimit-Remaining"); got != "1" {
		t.Fatalf("tenant B X-RateLimit-Remaining = %q, want 1", got)
	}
}

func TestRateLimitPerAPIKey(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_RATE_LIMIT_REQUESTS=100",
		"NEXO_RATE_LIMIT_API_KEY_REQUESTS=2",
		"NEXO_RATE_LIMIT_WINDOW_MS=60000",
	)
	merchantID := seedTenant(t, tenantID)
	keyOne := createTestAPIKey(t, api, api.token, merchantID, []string{"payments:read"})
	keyTwo := createTestAPIKey(t, api, api.token, merchantID, []string{"payments:read"})

	for i := 0; i < 2; i++ {
		resp := api.doWithAPIKey(http.MethodGet, "/v1/payments/pay_missing", nil, keyOne.Secret)
		if resp.Status != http.StatusNotFound {
			t.Fatalf("key one request %d status = %d, want 404; body=%s", i+1, resp.Status, resp.Body)
		}
		if got := resp.Header.Get("X-RateLimit-Limit"); got != "2" {
			t.Fatalf("key one request %d X-RateLimit-Limit = %q, want 2", i+1, got)
		}
	}
	limited := api.doWithAPIKey(http.MethodGet, "/v1/payments/pay_missing", nil, keyOne.Secret)
	if limited.Status != http.StatusTooManyRequests {
		t.Fatalf("key one third request status = %d, want 429; body=%s", limited.Status, limited.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", limited)
	if got := limited.Header.Get("X-RateLimit-Limit"); got != "2" {
		t.Fatalf("key 429 X-RateLimit-Limit = %q, want 2", got)
	}
	if got := limited.Header.Get("X-RateLimit-Remaining"); got != "0" {
		t.Fatalf("key 429 X-RateLimit-Remaining = %q, want 0", got)
	}
	if seconds, err := strconv.Atoi(limited.Header.Get("Retry-After")); err != nil || seconds < 1 {
		t.Fatalf("key 429 Retry-After = %q, want positive integer seconds", limited.Header.Get("Retry-After"))
	}

	// A second API key of the same tenant has its own bucket.
	otherKey := api.doWithAPIKey(http.MethodGet, "/v1/payments/pay_missing", nil, keyTwo.Secret)
	if otherKey.Status != http.StatusNotFound {
		t.Fatalf("key two request status = %d, want 404; body=%s", otherKey.Status, otherKey.Body)
	}
	// The tenant bucket still has capacity for operator tokens.
	admin := api.do(http.MethodGet, "/v1/payments/pay_missing", nil)
	if admin.Status != http.StatusNotFound {
		t.Fatalf("admin token request status = %d, want 404; body=%s", admin.Status, admin.Body)
	}
}
