package integration

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"
)

type paymentsPageDTO struct {
	Data       []paymentDTO `json:"data"`
	NextCursor string       `json:"next_cursor"`
}

type timelineDTO struct {
	Transitions        []map[string]any `json:"transitions"`
	Attempts           []attemptDTO     `json:"attempts"`
	ProviderOperations []map[string]any `json:"provider_operations"`
	LedgerEntries      []map[string]any `json:"ledger_entries"`
	WebhookDeliveries  []map[string]any `json:"webhook_deliveries"`
	RoutingDecision    map[string]any   `json:"routing_decision"`
}

func decodePaymentsPage(t *testing.T, resp apiResponse) paymentsPageDTO {
	t.Helper()
	var page paymentsPageDTO
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		t.Fatalf("decode payments page: %v; body=%s", err, resp.Body)
	}
	return page
}

func decodeTimeline(t *testing.T, resp apiResponse) timelineDTO {
	t.Helper()
	var timeline timelineDTO
	if err := json.Unmarshal(resp.Body, &timeline); err != nil {
		t.Fatalf("decode timeline: %v; body=%s", err, resp.Body)
	}
	return timeline
}

func TestListPaymentsFiltersPaginationAndIsolation(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	created := createPayment(t, api, merchantID, 5000, "EUR", "list-created")
	authorized := authorizedPayment(t, api, merchantID, "list-authorized")
	capturedCreate := authorizedPayment(t, api, merchantID, "list-captured")
	captureResp := api.do(http.MethodPost, "/v1/payments/"+capturedCreate.ID+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture status = %d, body=%s", captureResp.Status, captureResp.Body)
	}

	otherTenant := uniqueTenantID(t)
	otherAPI := startAPI(t, otherTenant)
	otherMerchant := seedTenant(t, otherTenant)
	otherPayment := createPayment(t, otherAPI, otherMerchant, 9000, "EUR", "other-tenant")

	allResp := api.do(http.MethodGet, "/v1/payments", nil)
	if allResp.Status != http.StatusOK {
		t.Fatalf("list payments status = %d, body=%s", allResp.Status, allResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments", allResp)
	all := decodePaymentsPage(t, allResp)
	if len(all.Data) != 3 {
		t.Fatalf("list payments count = %d, want 3; data=%+v", len(all.Data), all.Data)
	}
	if all.NextCursor != "" {
		t.Fatalf("next_cursor = %q, want empty", all.NextCursor)
	}
	for _, payment := range all.Data {
		if payment.ID == otherPayment.ID {
			t.Fatalf("list leaked payment from another tenant: %+v", payment)
		}
	}

	statusResp := api.do(http.MethodGet, "/v1/payments?status=CAPTURED", nil)
	if statusResp.Status != http.StatusOK {
		t.Fatalf("list by status = %d, body=%s", statusResp.Status, statusResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments", statusResp)
	filtered := decodePaymentsPage(t, statusResp)
	if len(filtered.Data) != 1 || filtered.Data[0].ID != capturedCreate.ID {
		t.Fatalf("CAPTURED filter = %+v, want only %s", filtered.Data, capturedCreate.ID)
	}

	merchantResp := api.do(http.MethodGet, "/v1/payments?merchant_id="+url.QueryEscape(merchantID), nil)
	if merchantResp.Status != http.StatusOK {
		t.Fatalf("list by merchant = %d, body=%s", merchantResp.Status, merchantResp.Body)
	}
	if got := len(decodePaymentsPage(t, merchantResp).Data); got != 3 {
		t.Fatalf("merchant filter count = %d, want 3", got)
	}

	from := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	emptyResp := api.do(http.MethodGet, "/v1/payments?created_from="+url.QueryEscape(from), nil)
	if emptyResp.Status != http.StatusOK {
		t.Fatalf("list created_from = %d, body=%s", emptyResp.Status, emptyResp.Body)
	}
	if got := len(decodePaymentsPage(t, emptyResp).Data); got != 0 {
		t.Fatalf("future created_from count = %d, want 0", got)
	}

	firstResp := api.do(http.MethodGet, "/v1/payments?limit=1", nil)
	if firstResp.Status != http.StatusOK {
		t.Fatalf("list limit=1 = %d, body=%s", firstResp.Status, firstResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments", firstResp)
	first := decodePaymentsPage(t, firstResp)
	if len(first.Data) != 1 || first.NextCursor == "" {
		t.Fatalf("first page = %+v, want one item and next_cursor", first)
	}
	seen := map[string]bool{first.Data[0].ID: true}
	cursor := first.NextCursor
	for i := 0; i < 5 && cursor != ""; i++ {
		nextResp := api.do(http.MethodGet, "/v1/payments?limit=1&cursor="+url.QueryEscape(cursor), nil)
		if nextResp.Status != http.StatusOK {
			t.Fatalf("list cursor page = %d, body=%s", nextResp.Status, nextResp.Body)
		}
		validateResponse(t, http.MethodGet, "/v1/payments", nextResp)
		next := decodePaymentsPage(t, nextResp)
		for _, payment := range next.Data {
			if seen[payment.ID] {
				t.Fatalf("cursor pagination repeated payment %s", payment.ID)
			}
			seen[payment.ID] = true
		}
		cursor = next.NextCursor
	}
	for _, id := range []string{created.ID, authorized.ID, capturedCreate.ID} {
		if !seen[id] {
			t.Fatalf("cursor pagination missed payment %s; seen=%v", id, seen)
		}
	}

	for _, query := range []string{"status=BOGUS", "limit=0", "cursor=not-a-cursor", "created_from=yesterday", "created_from=2026-12-27T00:00:00Z&created_to=2026-12-26T00:00:00Z"} {
		badResp := api.do(http.MethodGet, "/v1/payments?"+query, nil)
		if badResp.Status != http.StatusBadRequest {
			t.Fatalf("list with %s status = %d, want 400; body=%s", query, badResp.Status, badResp.Body)
		}
		validateResponse(t, http.MethodGet, "/v1/payments", badResp)
	}
}

func TestPaymentTimelineAggregatesEvidenceAndIsolatesTenant(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	created := createPayment(t, api, merchantID, 5000, "EUR", "timeline-created")
	createdResp := api.do(http.MethodGet, "/v1/payments/"+created.ID+"/timeline", nil)
	if createdResp.Status != http.StatusOK {
		t.Fatalf("created timeline status = %d, body=%s", createdResp.Status, createdResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/timeline", createdResp)
	createdTimeline := decodeTimeline(t, createdResp)
	if len(createdTimeline.Transitions) != 1 || createdTimeline.Transitions[0]["to_status"] != "CREATED" {
		t.Fatalf("created timeline transitions = %+v", createdTimeline.Transitions)
	}
	if len(createdTimeline.Attempts) != 0 || len(createdTimeline.ProviderOperations) != 0 ||
		len(createdTimeline.LedgerEntries) != 0 || len(createdTimeline.WebhookDeliveries) != 0 {
		t.Fatalf("created timeline should have no attempts, operations, ledger or deliveries: %+v", createdTimeline)
	}
	if createdTimeline.RoutingDecision != nil {
		t.Fatalf("created timeline routing_decision = %+v, want absent", createdTimeline.RoutingDecision)
	}

	capturedCreate := createPayment(t, api, merchantID, 7000, "EUR", "timeline-captured")
	if resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+capturedCreate.ID+"/authorize", nil, newKey("auth")); resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", resp.Status, resp.Body)
	}
	if resp := api.do(http.MethodPost, "/v1/payments/"+capturedCreate.ID+"/capture", nil); resp.Status != http.StatusOK {
		t.Fatalf("capture status = %d, body=%s", resp.Status, resp.Body)
	}

	timelineResp := api.do(http.MethodGet, "/v1/payments/"+capturedCreate.ID+"/timeline", nil)
	if timelineResp.Status != http.StatusOK {
		t.Fatalf("captured timeline status = %d, body=%s", timelineResp.Status, timelineResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/timeline", timelineResp)
	timeline := decodeTimeline(t, timelineResp)
	if len(timeline.Transitions) != 5 {
		t.Fatalf("captured timeline transitions = %d, want 5: %+v", len(timeline.Transitions), timeline.Transitions)
	}
	if timeline.Transitions[0]["to_status"] != "CREATED" || timeline.Transitions[len(timeline.Transitions)-1]["to_status"] != "CAPTURED" {
		t.Fatalf("captured timeline transition order = %+v", timeline.Transitions)
	}
	if len(timeline.Attempts) != 2 || timeline.Attempts[0].Operation != "AUTHORIZE" || timeline.Attempts[1].Operation != "CAPTURE" {
		t.Fatalf("captured timeline attempts = %+v", timeline.Attempts)
	}
	if len(timeline.ProviderOperations) != 2 {
		t.Fatalf("captured timeline provider operations = %d, want 2", len(timeline.ProviderOperations))
	}
	if len(timeline.LedgerEntries) != 1 {
		t.Fatalf("captured timeline ledger entries = %d, want 1", len(timeline.LedgerEntries))
	}
	postings, ok := timeline.LedgerEntries[0]["postings"].([]any)
	if !ok || len(postings) < 2 {
		t.Fatalf("ledger entry postings = %+v, want balanced postings", timeline.LedgerEntries[0]["postings"])
	}
	var debits, credits int64
	for _, raw := range postings {
		posting, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("posting is not an object: %+v", raw)
		}
		amount, ok := posting["amount"].(map[string]any)
		if !ok {
			t.Fatalf("posting amount is not an object: %+v", posting)
		}
		minor, ok := amount["minor_units"].(float64)
		if !ok {
			t.Fatalf("posting minor_units is not a number: %+v", amount)
		}
		switch posting["direction"] {
		case "DEBIT":
			debits += int64(minor)
		case "CREDIT":
			credits += int64(minor)
		}
	}
	if debits == 0 || debits != credits {
		t.Fatalf("ledger postings not balanced: debits=%d credits=%d", debits, credits)
	}
	if timeline.RoutingDecision == nil || timeline.RoutingDecision["provider_id"] == "" {
		t.Fatalf("captured timeline routing_decision = %+v, want provider", timeline.RoutingDecision)
	}

	otherTenant := uniqueTenantID(t)
	otherAPI := startAPI(t, otherTenant)
	otherMerchant := seedTenant(t, otherTenant)
	otherPayment := createPayment(t, otherAPI, otherMerchant, 9000, "EUR", "timeline-other")

	crossResp := api.do(http.MethodGet, "/v1/payments/"+otherPayment.ID+"/timeline", nil)
	if crossResp.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant timeline status = %d, want 404; body=%s", crossResp.Status, crossResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/timeline", crossResp)

	missingResp := api.do(http.MethodGet, "/v1/payments/pay_missing/timeline", nil)
	if missingResp.Status != http.StatusNotFound {
		t.Fatalf("missing timeline status = %d, want 404", missingResp.Status)
	}
}
