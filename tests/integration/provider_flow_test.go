package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/ricardober93/nexo/internal/providers"
)

type simulatorClient struct {
	baseURL  string
	cmd      *exec.Cmd
	logs     *syncBuffer
	done     chan error
	stopOnce bool
	exitErr  error
}

func startProviderSimulator(t *testing.T) *simulatorClient {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve simulator port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	cmd := exec.Command(simulatorBinary)
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(),
		"NEXO_DATABASE_URL="+dbURL,
		"NEXO_SIMULATOR_ADDR="+addr,
		"NEXO_SIMULATOR_AUTO_MIGRATE=true",
		"NEXO_LOG_LEVEL=error",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start simulator: %v", err)
	}
	sim := &simulatorClient{
		baseURL: "http://" + addr,
		cmd:     cmd,
		logs:    out,
		done:    make(chan error, 1),
	}
	go func() { sim.done <- cmd.Wait() }()

	t.Cleanup(func() {
		sim.stop()
		if t.Failed() {
			t.Logf("simulator logs:\n%s", out.String())
		}
	})

	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := client.Get(sim.baseURL + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return sim
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("simulator not ready in time; logs:\n%s", out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *simulatorClient) stop() {
	if s.stopOnce || s.cmd.Process == nil {
		return
	}
	s.stopOnce = true
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case s.exitErr = <-s.done:
	case <-time.After(5 * time.Second):
		_ = s.cmd.Process.Kill()
		s.exitErr = <-s.done
	}
}

func (s *simulatorClient) setFault(t *testing.T, provider string, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal fault: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, s.baseURL+"/_simulator/"+provider+"/faults", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("new fault request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("set fault: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set fault status = %d", resp.StatusCode)
	}
}

func (s *simulatorClient) clearFault(t *testing.T, provider, operation string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, s.baseURL+"/_simulator/"+provider+"/faults/"+operation, nil)
	if err != nil {
		t.Fatalf("new clear fault request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("clear fault: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear fault status = %d", resp.StatusCode)
	}
}

func providersConfigJSON(provider, baseURL string) string {
	cfg := []providers.ProviderConfig{{
		ID:        provider,
		BaseURL:   baseURL,
		TimeoutMS: 5000,
		Capabilities: providers.Capabilities{
			ProviderID:     provider,
			Currencies:     []string{"EUR", "USD"},
			Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
			MinAmountMinor: 1,
			MaxAmountMinor: 1_000_000_000_000,
		},
	}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestProviderFlowWithSimulator(t *testing.T) {
	tenantID := uniqueTenantID(t)
	sim := startProviderSimulator(t)
	providerID := "alpha-pay"
	api := startAPI(t, tenantID,
		"NEXO_PROVIDERS="+providersConfigJSON(providerID, sim.baseURL),
		"NEXO_DEFAULT_PROVIDER_ID="+providerID,
	)
	merchantID := seedTenant(t, tenantID)

	created := createPayment(t, api, merchantID, 100000, "EUR", "order-provider-flow")
	authResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+created.ID+"/authorize", nil, newKey("auth-provider"))
	if authResp.Status != http.StatusOK {
		t.Fatalf("authorize status = %d, body=%s", authResp.Status, authResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", authResp)
	authorized := decodePayment(t, authResp)
	if authorized.Status != "AUTHORIZED" {
		t.Fatalf("authorized payment = %+v", authorized)
	}
	attempts := listAttempts(t, api, created.ID)
	if len(attempts) != 1 || attempts[0].ProviderID != providerID || attempts[0].Status != "SUCCEEDED" {
		t.Fatalf("attempts after authorize = %+v", attempts)
	}
	if attempts[0].ProviderReference == "" {
		t.Fatal("authorize attempt has no provider reference")
	}

	captureResp := api.do(http.MethodPost, "/v1/payments/"+created.ID+"/capture", nil)
	if captureResp.Status != http.StatusOK {
		t.Fatalf("capture status = %d, body=%s", captureResp.Status, captureResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/capture", captureResp)
	captured := decodePayment(t, captureResp)
	if captured.Status != "CAPTURED" || captured.CapturedAmount.MinorUnits != 100000 {
		t.Fatalf("captured payment = %+v", captured)
	}

	// A lost provider response leaves the payment UNKNOWN, and GetStatus with
	// the same provider idempotency key recovers the confirmed operation.
	sim.setFault(t, providerID, map[string]any{
		"operation": providers.OperationAuthorize,
		"mode":      "DROP_RESPONSE",
		"remaining": 1,
	})
	unknownPayment := createPayment(t, api, merchantID, 100000, "EUR", "order-provider-drop")
	dropResp := api.doIdempotent(http.MethodPost, "/v1/payments/"+unknownPayment.ID+"/authorize", nil, newKey("auth-drop"))
	if dropResp.Status != http.StatusAccepted {
		t.Fatalf("dropped authorize status = %d, want 202; body=%s", dropResp.Status, dropResp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments/{id}/authorize", dropResp)
	if got := decodePayment(t, dropResp); got.Status != "UNKNOWN" {
		t.Fatalf("dropped authorize payment = %+v, want UNKNOWN", got)
	}

	attemptID := scalarString(t, `
		SELECT id FROM payments_attempts
		WHERE tenant_id = $1 AND payment_id = $2
		ORDER BY created_at DESC LIMIT 1`, tenantID, unknownPayment.ID)
	gateway, err := providers.NewHTTPGateway(providers.ProviderConfig{
		ID:        providerID,
		BaseURL:   sim.baseURL,
		TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatalf("NewHTTPGateway() unexpected error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: providerID, IdempotencyKey: attemptID})
	if err != nil {
		t.Fatalf("GetStatus() unexpected error = %v", err)
	}
	if status.Status != providers.StatusSucceeded || status.ProviderReference == "" {
		t.Fatalf("GetStatus() = %+v, want SUCCEEDED with reference", status)
	}
	unknownStatus, err := gateway.GetStatus(ctx, providers.StatusRequest{ProviderID: providerID, IdempotencyKey: "unknown-key"})
	if err != nil || unknownStatus.Status != providers.StatusNotFound {
		t.Fatalf("GetStatus(unknown) = %+v, %v", unknownStatus, err)
	}
}
