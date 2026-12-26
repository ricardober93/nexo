//go:build chaos

package chaos

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

func TestTimeoutAfterAuthorizeEffect(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	payment := env.CreatePayment(t, 12345, "EUR", "chaos-timeout-authorize")
	env.CutProviderResponse("alpha-pay", 1500*time.Millisecond)
	started := time.Now()
	status, authorized, raw := env.AuthorizePayment(t, payment.ID, "chaos-authorize-"+payment.ID)
	detection := time.Since(started)
	if status != http.StatusAccepted {
		t.Fatalf("authorize status = %d, want 202; body=%s", status, raw)
	}
	if authorized.Status != "UNKNOWN" {
		t.Fatalf("payment after dropped response = %+v, want UNKNOWN", authorized)
	}
	t.Logf("timeout after authorize: detection=%s status=%s", detection, authorized.Status)

	env.RestoreProviderResponse("alpha-pay")
	recovery := env.WaitForPaymentStatus(t, payment.ID, "AUTHORIZED", 15*time.Second)
	t.Logf("timeout after authorize: recovery=%s final_status=AUTHORIZED", recovery)

	invariants := env.AssertFinancialInvariants(t)
	if invariants.PaymentsChecked < 1 {
		t.Fatalf("invariant report checked %d payments, want >=1", invariants.PaymentsChecked)
	}
	logChaosReport(t, Report{
		Experiment:    "TestTimeoutAfterAuthorizeEffect",
		InjectedFault: "respuesta de AUTHORIZE retrasada 1500ms en Toxiproxy con deadline de 400ms",
		Invariants:    invariants,
		DetectionTime: detection,
		RecoveryTime:  recovery,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

func TestTimeoutAfterCaptureEffect(t *testing.T) {
	env := harness.Start(t, harness.Options{})
	payment := env.CreatePayment(t, 23456, "EUR", "chaos-timeout-capture")
	authStatus, authPayment, authRaw := env.AuthorizePayment(t, payment.ID, "chaos-auth-"+payment.ID)
	if authStatus != http.StatusOK || authPayment.Status != "AUTHORIZED" {
		t.Fatalf("authorize status=%d payment=%+v body=%s", authStatus, authPayment, authRaw)
	}

	env.CutProviderResponse("alpha-pay", 1500*time.Millisecond)
	started := time.Now()
	status, captured, raw := env.CapturePayment(t, payment.ID)
	detection := time.Since(started)
	if status != http.StatusAccepted {
		t.Fatalf("capture status = %d, want 202; body=%s", status, raw)
	}
	if captured.Status != "UNKNOWN" {
		t.Fatalf("payment after dropped capture response = %+v, want UNKNOWN", captured)
	}
	t.Logf("timeout after capture: detection=%s status=%s", detection, captured.Status)

	env.RestoreProviderResponse("alpha-pay")
	recoveryStart := time.Now()
	from := time.Now().UTC().Add(-time.Minute)
	to := time.Now().UTC().Add(time.Minute)
	runID := env.StartReconciliationRun(t, "alpha-pay", from, to)
	runTime := env.WaitForReconciliationRun(t, runID, "COMPLETED", 15*time.Second)
	recovery := env.WaitForPaymentStatus(t, payment.ID, "CAPTURED", 15*time.Second)
	totalRecovery := time.Since(recoveryStart)
	t.Logf("timeout after capture: run=%s recovery=%s final_status=CAPTURED", runTime, recovery)

	ledgerEntries := timelineLedgerEntries(t, env, payment.ID)
	captureEntries := 0
	for _, entry := range ledgerEntries {
		if entry.SourceType == "capture" {
			captureEntries++
		}
	}
	if captureEntries != 1 {
		t.Fatalf("capture ledger entries = %d, want 1", captureEntries)
	}
	invariants := env.AssertFinancialInvariants(t)
	logChaosReport(t, Report{
		Experiment:    "TestTimeoutAfterCaptureEffect",
		InjectedFault: "respuesta de CAPTURE retrasada 1500ms en Toxiproxy con deadline de 400ms",
		Invariants:    invariants,
		DetectionTime: detection,
		RecoveryTime:  totalRecovery,
		Environment:   env.Environment(),
		Date:          time.Now().UTC(),
		Reproduced:    true,
	})
}

type timelineResponse struct {
	LedgerEntries []struct {
		ID         string `json:"id"`
		SourceType string `json:"source_type"`
	} `json:"ledger_entries"`
}

func timelineLedgerEntries(t *testing.T, env *harness.Env, paymentID string) []struct {
	ID         string `json:"id"`
	SourceType string `json:"source_type"`
} {
	t.Helper()
	status, raw := env.Do(t, http.MethodGet, "/v1/payments/"+paymentID+"/timeline", nil, "")
	if status != http.StatusOK {
		t.Fatalf("timeline status=%d body=%s", status, raw)
	}
	var timeline timelineResponse
	if err := json.Unmarshal(raw, &timeline); err != nil {
		t.Fatalf("decode timeline: %v body=%s", err, raw)
	}
	return timeline.LedgerEntries
}
