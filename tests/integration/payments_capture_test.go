package integration

import (
	"net/http"
	"testing"
)

func authorizedPayment(t *testing.T, api *apiClient, merchantID, reference string) paymentDTO {
	t.Helper()
	created := createPayment(t, api, merchantID, 100000, "EUR", reference)
	resp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth"))
	if resp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", resp)
	payment := decodePayment(t, resp)
	if payment.Status != "AUTHORIZED" {
		t.Fatalf("authorize status field = %s, want AUTHORIZED", payment.Status)
	}
	return payment
}

func listAttempts(t *testing.T, api *apiClient, paymentID string) []attemptDTO {
	t.Helper()
	resp := api.do(http.MethodGet, "/v1/payments/"+paymentID+"/attempts", nil)
	if resp.Status != http.StatusOK {
		t.Fatalf("list attempts status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}/attempts", resp)
	return decodeAttemptsPage(t, resp).Data
}

func TestCaptureLifecycle(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-capture")

	captureResp := api.do(http.MethodPost, "/v1/payments/"+authorized.ID+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture status = %d, body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	captured := decodePayment(t, captureResp)
	if captured.Status != "CAPTURED" || captured.Version != 5 {
		t.Fatalf("captured status/version = %s/%d, want CAPTURED/5", captured.Status, captured.Version)
	}
	if captured.CapturedAmount.MinorUnits != 100000 || captured.CapturedAmount.Currency != "EUR" {
		t.Fatalf("captured amount = %+v, want 100000 EUR", captured.CapturedAmount)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+captured.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d, body=%s", getResp.Status, getResp.Body)
	}
	validateResponse(t, http.MethodGet, "/v1/payments/{id}", getResp)
	got := decodePayment(t, getResp)
	if got.Status != "CAPTURED" || got.CapturedAmount.MinorUnits != 100000 || got.Version != 5 {
		t.Fatalf("get payment after capture = %+v", got)
	}

	attempts := listAttempts(t, api, captured.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	if attempts[0].Operation != "AUTHORIZE" || attempts[0].Status != "SUCCEEDED" {
		t.Fatalf("first attempt = %+v", attempts[0])
	}
	if attempts[1].Operation != "CAPTURE" || attempts[1].Status != "SUCCEEDED" || attempts[1].ProviderReference == "" {
		t.Fatalf("capture attempt = %+v", attempts[1])
	}

	second := api.do(http.MethodPost, "/v1/payments/"+captured.ID+"/capture", nil)
	if second.Status != http.StatusConflict {
		t.Fatalf("second capture status = %d, want 409; body=%s", second.Status, second.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", second)
	if problem := decodeProblem(t, second); problem.Code != "STATE_CONFLICT" {
		t.Fatalf("second capture problem = %+v", problem)
	}

	attemptsAfter := listAttempts(t, api, captured.ID)
	if len(attemptsAfter) != 2 {
		t.Fatalf("attempts after rejected capture = %d, want 2", len(attemptsAfter))
	}
	afterResp := api.do(http.MethodGet, "/v1/payments/"+captured.ID, nil)
	if afterResp.Status != http.StatusOK {
		t.Fatalf("get payment after rejected capture status = %d", afterResp.Status)
	}
	after := decodePayment(t, afterResp)
	if after.Status != "CAPTURED" || after.CapturedAmount.MinorUnits != 100000 || after.Version != 5 {
		t.Fatalf("payment changed after rejected capture: %+v", after)
	}
}

func TestCapturePartialAmountRejected(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-partial-capture")

	partial := api.do(http.MethodPost, "/v1/payments/"+authorized.ID+"/capture", map[string]any{
		"amount": map[string]any{"minor_units": 50000, "currency": "EUR"},
	})
	if partial.Status != http.StatusUnprocessableEntity {
		t.Fatalf("partial capture status = %d, want 422; body=%s", partial.Status, partial.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", partial)
	if problem := decodeProblem(t, partial); problem.Code != "VALIDATION_ERROR" {
		t.Fatalf("partial capture problem = %+v", problem)
	}

	stillResp := api.do(http.MethodGet, "/v1/payments/"+authorized.ID, nil)
	if stillResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", stillResp.Status)
	}
	still := decodePayment(t, stillResp)
	if still.Status != "AUTHORIZED" || still.CapturedAmount.MinorUnits != 0 || still.Version != 3 {
		t.Fatalf("payment changed after partial capture: %+v", still)
	}
	if attempts := listAttempts(t, api, authorized.ID); len(attempts) != 1 {
		t.Fatalf("attempts after partial capture = %d, want 1", len(attempts))
	}

	full := api.do(http.MethodPost, "/v1/payments/"+authorized.ID+"/capture", map[string]any{
		"amount": map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if full.Status != http.StatusOK {
		t.Fatalf("full capture status = %d, body=%s", full.Status, full.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", full)
	if payment := decodePayment(t, full); payment.Status != "CAPTURED" || payment.CapturedAmount.MinorUnits != 100000 {
		t.Fatalf("full capture payment = %+v", payment)
	}
}

func TestConcurrentCaptures(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-concurrent-capture")
	path := "/v1/payments/" + authorized.ID + "/capture"

	results := doConcurrently(api, []requestSpec{{method: http.MethodPost, path: path}, {method: http.MethodPost, path: path}})

	okCount, conflictCount := 0, 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("concurrent capture request error: %v", result.err)
		}
		validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", result.resp)
		switch result.resp.Status {
		case http.StatusOK:
			okCount++
			if payment := decodePayment(t, result.resp); payment.Status != "CAPTURED" {
				t.Fatalf("successful concurrent capture status = %s, want CAPTURED", payment.Status)
			}
		case http.StatusConflict:
			conflictCount++
			if problem := decodeProblem(t, result.resp); problem.Code != "STATE_CONFLICT" {
				t.Fatalf("conflict problem = %+v", problem)
			}
		default:
			t.Fatalf("unexpected concurrent capture status = %d, body=%s", result.resp.Status, result.resp.Body)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent captures: ok=%d conflict=%d, want 1 and 1", okCount, conflictCount)
	}

	getResp := api.do(http.MethodGet, "/v1/payments/"+authorized.ID, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getResp.Status)
	}
	got := decodePayment(t, getResp)
	if got.Status != "CAPTURED" || got.CapturedAmount.MinorUnits != 100000 || got.Version != 5 {
		t.Fatalf("payment after concurrent captures = %+v", got)
	}

	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts after concurrent captures = %d, want 2", len(attempts))
	}
	captureAttempts := 0
	for _, attempt := range attempts {
		if attempt.Operation == "CAPTURE" {
			captureAttempts++
			if attempt.Status != "SUCCEEDED" {
				t.Fatalf("capture attempt status = %s, want SUCCEEDED", attempt.Status)
			}
		}
	}
	if captureAttempts != 1 {
		t.Fatalf("capture attempts = %d, want 1", captureAttempts)
	}

	capturedMinor := scalarInt(t, `SELECT captured_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, authorized.ID)
	if capturedMinor != 100000 {
		t.Fatalf("stored captured_minor = %d, want 100000", capturedMinor)
	}
	succeededCaptures := scalarInt(t, `SELECT count(*) FROM payments_attempts WHERE tenant_id = $1 AND payment_id = $2 AND operation = 'CAPTURE' AND status = 'SUCCEEDED'`, tenantID, authorized.ID)
	if succeededCaptures != 1 {
		t.Fatalf("succeeded capture attempts = %d, want 1", succeededCaptures)
	}
}

func TestCaptureAndCancelRace(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-capture-cancel-race")
	base := "/v1/payments/" + authorized.ID

	results := doConcurrently(api, []requestSpec{
		{method: http.MethodPost, path: base + "/capture"},
		{method: http.MethodPost, path: base + "/cancel"},
	})

	okCount, conflictCount := 0, 0
	for _, result := range results {
		if result.err != nil {
			t.Fatalf("concurrent request error: %v", result.err)
		}
		switch result.resp.Status {
		case http.StatusOK:
			okCount++
			payment := decodePayment(t, result.resp)
			if payment.Status != "CAPTURED" && payment.Status != "CANCELED" {
				t.Fatalf("winner status = %s, want CAPTURED or CANCELED", payment.Status)
			}
		case http.StatusConflict:
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent status = %d, body=%s", result.resp.Status, result.resp.Body)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("capture/cancel race: ok=%d conflict=%d, want 1 and 1", okCount, conflictCount)
	}

	getResp := api.do(http.MethodGet, base, nil)
	if getResp.Status != http.StatusOK {
		t.Fatalf("get payment status = %d", getResp.Status)
	}
	got := decodePayment(t, getResp)
	attempts := listAttempts(t, api, authorized.ID)
	capturedMinor := scalarInt(t, `SELECT captured_minor FROM payments_payment_intents WHERE tenant_id = $1 AND id = $2`, tenantID, authorized.ID)

	switch got.Status {
	case "CAPTURED":
		if got.CapturedAmount.MinorUnits != 100000 || capturedMinor != 100000 {
			t.Fatalf("CAPTURED payment with wrong captured amount: %+v, stored=%d", got, capturedMinor)
		}
		if len(attempts) != 2 || attempts[1].Operation != "CAPTURE" || attempts[1].Status != "SUCCEEDED" {
			t.Fatalf("attempts for CAPTURED payment = %+v", attempts)
		}
	case "CANCELED":
		if got.CapturedAmount.MinorUnits != 0 || capturedMinor != 0 {
			t.Fatalf("CANCELED payment with captured amount: %+v, stored=%d", got, capturedMinor)
		}
		if len(attempts) != 2 || attempts[1].Operation != "CANCEL" || attempts[1].Status != "SUCCEEDED" {
			t.Fatalf("attempts for CANCELED payment = %+v", attempts)
		}
	default:
		t.Fatalf("final status = %s, want CAPTURED or CANCELED", got.Status)
	}
}

func TestCaptureDeclinedReturnsToAuthorized(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_STUB_CAPTURE_OUTCOME=FAILED",
		"NEXO_STUB_FAILURE_CLASS=DECLINED",
	)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-capture-declined")

	captureResp := api.do(http.MethodPost, "/v1/payments/"+authorized.ID+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("declined capture status = %d, want 200; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	payment := decodePayment(t, captureResp)
	if payment.Status != "AUTHORIZED" || payment.CapturedAmount.MinorUnits != 0 || payment.Version != 5 {
		t.Fatalf("payment after declined capture = %+v", payment)
	}

	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	last := attempts[1]
	if last.Operation != "CAPTURE" || last.Status != "FAILED" || last.FailureClass != "DECLINED" {
		t.Fatalf("capture attempt = %+v", last)
	}

	cancelResp := api.do(http.MethodPost, "/v1/payments/"+authorized.ID+"/cancel", nil)
	if cancelResp.Status != http.StatusOK {
		t.Fatalf("cancel after declined capture status = %d, body=%s", cancelResp.Status, cancelResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelResp)
	if canceled := decodePayment(t, cancelResp); canceled.Status != "CANCELED" {
		t.Fatalf("payment after cancel = %+v", canceled)
	}
}

func TestCaptureUnknownBlocksOperations(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID, "NEXO_STUB_CAPTURE_OUTCOME=UNKNOWN")
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-capture-unknown")
	base := "/v1/payments/" + authorized.ID

	captureResp := api.do(http.MethodPost, base+"/capture", nil)
	if captureResp.Status != http.StatusAccepted {
		t.Fatalf("unknown capture status = %d, want 202; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	payment := decodePayment(t, captureResp)
	if payment.Status != "UNKNOWN" || payment.CapturedAmount.MinorUnits != 0 || payment.Version != 5 {
		t.Fatalf("payment after unknown capture = %+v", payment)
	}

	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	last := attempts[1]
	if last.Operation != "CAPTURE" || last.Status != "UNKNOWN" || last.FailureClass != "UNKNOWN_OUTCOME" {
		t.Fatalf("capture attempt = %+v", last)
	}

	blocked := []struct {
		name       string
		method     string
		path       string
		pathSchema string
	}{
		{name: "capture", method: http.MethodPost, path: base + "/capture", pathSchema: "/v1/payments/{id}/capture"},
		{name: "cancel", method: http.MethodPost, path: base + "/cancel", pathSchema: "/v1/payments/{id}/cancel"},
		{name: "authorize", method: http.MethodPost, path: base + "/authorize", pathSchema: "/v1/payments/{id}/authorize"},
	}
	for _, tc := range blocked {
		resp := api.doIdempotent(tc.method, tc.path, nil, newKey("blocked"))
		if resp.Status != http.StatusConflict {
			t.Fatalf("%s on UNKNOWN status = %d, want 409; body=%s", tc.name, resp.Status, resp.Body)
		}
		validateResponse(t, tc.method, tc.pathSchema, resp)
		if problem := decodeProblem(t, resp); problem.Code != "STATE_CONFLICT" {
			t.Fatalf("%s on UNKNOWN problem = %+v", tc.name, problem)
		}
	}

	if after := listAttempts(t, api, authorized.ID); len(after) != 2 {
		t.Fatalf("attempts after blocked operations = %d, want 2", len(after))
	}
}

func TestCancelBeforeAuthorization(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	created := createPayment(t, api, merchantID, 100000, "EUR", "order-cancel-created")
	base := "/v1/payments/" + created.ID

	cancelResp := api.do(http.MethodPost, base+"/cancel", nil)
	if cancelResp.Status != http.StatusOK {
		t.Fatalf("cancel status = %d, body=%s", cancelResp.Status, cancelResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelResp)
	canceled := decodePayment(t, cancelResp)
	if canceled.Status != "CANCELED" || canceled.Version != 2 || canceled.CapturedAmount.MinorUnits != 0 {
		t.Fatalf("payment after cancel = %+v", canceled)
	}
	if attempts := listAttempts(t, api, created.ID); len(attempts) != 0 {
		t.Fatalf("attempts after cancel before authorization = %d, want 0", len(attempts))
	}

	authorizeResp := api.doIdempotent(http.MethodPost, base+"/authorize", nil, newKey("auth-after-cancel"))
	if authorizeResp.Status != http.StatusConflict {
		t.Fatalf("authorize after cancel status = %d, want 409; body=%s", authorizeResp.Status, authorizeResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authorizeResp)

	captureResp := api.do(http.MethodPost, base+"/capture", nil)
	if captureResp.Status != http.StatusConflict {
		t.Fatalf("capture after cancel status = %d, want 409; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)

	secondCancel := api.do(http.MethodPost, base+"/cancel", nil)
	if secondCancel.Status != http.StatusConflict {
		t.Fatalf("second cancel status = %d, want 409; body=%s", secondCancel.Status, secondCancel.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", secondCancel)
}

func TestCancelAuthorized(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-cancel-authorized")
	base := "/v1/payments/" + authorized.ID

	cancelResp := api.do(http.MethodPost, base+"/cancel", nil)
	if cancelResp.Status != http.StatusOK {
		t.Fatalf("cancel status = %d, body=%s", cancelResp.Status, cancelResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelResp)
	canceled := decodePayment(t, cancelResp)
	if canceled.Status != "CANCELED" || canceled.Version != 5 || canceled.CapturedAmount.MinorUnits != 0 {
		t.Fatalf("payment after cancel = %+v", canceled)
	}

	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	last := attempts[1]
	if last.Operation != "CANCEL" || last.Status != "SUCCEEDED" || last.ProviderReference == "" {
		t.Fatalf("cancel attempt = %+v", last)
	}

	captureResp := api.do(http.MethodPost, base+"/capture", nil)
	if captureResp.Status != http.StatusConflict {
		t.Fatalf("capture after cancel status = %d, want 409; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)

	secondCancel := api.do(http.MethodPost, base+"/cancel", nil)
	if secondCancel.Status != http.StatusConflict {
		t.Fatalf("second cancel status = %d, want 409; body=%s", secondCancel.Status, secondCancel.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", secondCancel)
}

func TestCancelDeclinedReturnsToAuthorized(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID,
		"NEXO_STUB_CANCEL_OUTCOME=FAILED",
		"NEXO_STUB_FAILURE_CLASS=DECLINED",
	)
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-cancel-declined")
	base := "/v1/payments/" + authorized.ID

	cancelResp := api.do(http.MethodPost, base+"/cancel", nil)
	if cancelResp.Status != http.StatusOK {
		t.Fatalf("declined cancel status = %d, want 200; body=%s", cancelResp.Status, cancelResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelResp)
	payment := decodePayment(t, cancelResp)
	if payment.Status != "AUTHORIZED" || payment.Version != 5 {
		t.Fatalf("payment after declined cancel = %+v", payment)
	}
	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	last := attempts[1]
	if last.Operation != "CANCEL" || last.Status != "FAILED" || last.FailureClass != "DECLINED" {
		t.Fatalf("cancel attempt = %+v", last)
	}

	captureResp := api.do(http.MethodPost, base+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture after declined cancel status = %d, body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	if captured := decodePayment(t, captureResp); captured.Status != "CAPTURED" {
		t.Fatalf("payment after capture = %+v", captured)
	}
}

func TestCancelUnknownOutcome(t *testing.T) {
	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID, "NEXO_STUB_CANCEL_OUTCOME=UNKNOWN")
	merchantID := seedTenant(t, tenantID)
	authorized := authorizedPayment(t, api, merchantID, "order-cancel-unknown")
	base := "/v1/payments/" + authorized.ID

	cancelResp := api.do(http.MethodPost, base+"/cancel", nil)
	if cancelResp.Status != http.StatusAccepted {
		t.Fatalf("unknown cancel status = %d, want 202; body=%s", cancelResp.Status, cancelResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/cancel", cancelResp)
	payment := decodePayment(t, cancelResp)
	if payment.Status != "UNKNOWN" || payment.Version != 5 {
		t.Fatalf("payment after unknown cancel = %+v", payment)
	}
	attempts := listAttempts(t, api, authorized.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	last := attempts[1]
	if last.Operation != "CANCEL" || last.Status != "UNKNOWN" || last.FailureClass != "UNKNOWN_OUTCOME" {
		t.Fatalf("cancel attempt = %+v", last)
	}

	captureResp := api.do(http.MethodPost, base+"/capture", nil)
	if captureResp.Status != http.StatusConflict {
		t.Fatalf("capture on UNKNOWN status = %d, want 409; body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
}
