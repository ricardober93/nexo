package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

var (
	dbURL          string
	testHTTPClient = &http.Client{Timeout: 10 * time.Second}
)

func TestMain(m *testing.M) {
	if os.Getenv("NEXO_SIMULATOR_TEST_HELPER") == "1" {
		if err := run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	ctx := context.Background()

	container, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("nexo"),
		tcpostgres.WithUsername("nexo"),
		tcpostgres.WithPassword("nexo"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(120*time.Second),
		),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres container:", err)
		return 1
	}
	defer func() { _ = container.Terminate(ctx) }()

	dbURL, err = container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve database url:", err)
		return 1
	}

	return m.Run()
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type simulatorProcess struct {
	baseURL  string
	cmd      *exec.Cmd
	logs     *syncBuffer
	done     chan error
	stopOnce sync.Once
	exitErr  error
}

func startSimulator(t *testing.T, extraEnv ...string) *simulatorProcess {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	cmd := exec.Command(executable)
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(),
		"NEXO_SIMULATOR_TEST_HELPER=1",
		"NEXO_DATABASE_URL="+dbURL,
		"NEXO_SIMULATOR_ADDR="+addr,
		"NEXO_SIMULATOR_AUTO_MIGRATE=true",
		"NEXO_LOG_LEVEL=error",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start simulator: %v", err)
	}

	proc := &simulatorProcess{
		baseURL: "http://" + addr,
		cmd:     cmd,
		logs:    out,
		done:    make(chan error, 1),
	}
	go func() { proc.done <- cmd.Wait() }()

	t.Cleanup(func() {
		_ = proc.stop()
		if t.Failed() {
			t.Logf("simulator logs:\n%s", out.String())
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := testHTTPClient.Get(proc.baseURL + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return proc
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("simulator not ready in time; logs:\n%s", out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (p *simulatorProcess) stop() error {
	p.stopOnce.Do(func() {
		if p.cmd.Process == nil {
			return
		}
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case p.exitErr = <-p.done:
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			p.exitErr = <-p.done
		}
	})
	return p.exitErr
}

type amountDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type operationResponse struct {
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	Amount            amountDTO `json:"amount"`
	OccurredAt        time.Time `json:"occurred_at"`
}

type errorResponse struct {
	Status     int    `json:"status"`
	Code       string `json:"code"`
	ErrorClass string `json:"error_class"`
}

type statementLine struct {
	ProviderReference string    `json:"provider_reference"`
	IdempotencyKey    string    `json:"idempotency_key"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	Amount            int64     `json:"amount"`
	Currency          string    `json:"currency"`
	OccurredAt        time.Time `json:"occurred_at"`
}

func sendJSON(method, url string, payload any) (int, []byte, error) {
	var reader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := testHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

func mustJSON(t *testing.T, method, url string, payload any) (int, []byte) {
	t.Helper()
	status, body, err := sendJSON(method, url, payload)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return status, body
}

func decodeOperation(t *testing.T, body []byte) operationResponse {
	t.Helper()
	var out operationResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode operation: %v; body=%s", err, body)
	}
	return out
}

func decodeError(t *testing.T, body []byte) errorResponse {
	t.Helper()
	var out errorResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode error: %v; body=%s", err, body)
	}
	return out
}

func authorizePayload(key string) map[string]any {
	return map[string]any{
		"idempotency_key": key,
		"payment_id":      "pay_test",
		"reference":       "order-1",
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	}
}

func TestSimulatorLatencyAndFaultModes(t *testing.T) {
	proc := startSimulator(t)

	// Latency fault configured through the control API.
	status, body := mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/faults", map[string]any{
		"operation": "AUTHORIZE", "mode": "LATENCY", "remaining": 1, "latency_ms": 500,
	})
	if status != http.StatusOK {
		t.Fatalf("set latency fault status = %d body=%s", status, body)
	}
	start := time.Now()
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/authorize", authorizePayload("latency-key"))
	elapsed := time.Since(start)
	if status != http.StatusOK {
		t.Fatalf("latency authorize status = %d body=%s", status, body)
	}
	if elapsed < 500*time.Millisecond {
		t.Fatalf("authorize elapsed = %s, want >= 500ms", elapsed)
	}
	if op := decodeOperation(t, body); op.Status != "SUCCEEDED" {
		t.Fatalf("latency authorize result = %+v", op)
	}

	// DECLINE: processed and persisted as FAILED with a definitive failure.
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/faults", map[string]any{
		"operation": "AUTHORIZE", "mode": "DECLINE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set decline fault status = %d body=%s", status, body)
	}
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/authorize", authorizePayload("decline-key"))
	if status != http.StatusOK {
		t.Fatalf("decline authorize status = %d body=%s", status, body)
	}
	declined := decodeOperation(t, body)
	if declined.Status != "FAILED" || declined.FailureClass != "DECLINED" || declined.ProviderReference != "" {
		t.Fatalf("decline result = %+v", declined)
	}
	status, body = mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/alpha-pay/operations/decline-key", nil)
	if status != http.StatusOK || decodeOperation(t, body).Status != "FAILED" {
		t.Fatalf("decline status query = %d %s", status, body)
	}
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/authorize", authorizePayload("after-decline-key"))
	if status != http.StatusOK || decodeOperation(t, body).Status != "SUCCEEDED" {
		t.Fatalf("authorize after one-shot decline = %d %s", status, body)
	}

	// UNAVAILABLE: no effect and nothing persisted.
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/faults", map[string]any{
		"operation": "CAPTURE", "mode": "UNAVAILABLE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set unavailable fault status = %d body=%s", status, body)
	}
	capturePayload := map[string]any{
		"idempotency_key": "unavailable-key",
		"payment_id":      "pay_test",
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	}
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/capture", capturePayload)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("unavailable capture status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "PROVIDER_UNAVAILABLE" || problem.ErrorClass != "NO_EFFECT" {
		t.Fatalf("unavailable problem = %+v", problem)
	}
	status, _ = mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/alpha-pay/operations/unavailable-key", nil)
	if status != http.StatusNotFound {
		t.Fatalf("status of unavailable operation = %d, want 404", status)
	}
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/capture", map[string]any{
		"idempotency_key": "after-unavailable-key",
		"payment_id":      "pay_test",
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusOK || decodeOperation(t, body).Status != "SUCCEEDED" {
		t.Fatalf("capture after one-shot unavailability = %d %s", status, body)
	}

	// DROP_RESPONSE: processed, response lost, replay returns the stored result.
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/faults", map[string]any{
		"operation": "CANCEL", "mode": "DROP_RESPONSE", "remaining": 1,
	})
	if status != http.StatusOK {
		t.Fatalf("set drop fault status = %d body=%s", status, body)
	}
	cancelPayload := map[string]any{"idempotency_key": "drop-key", "payment_id": "pay_test"}
	if _, _, err := sendJSON(http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/cancel", cancelPayload); err == nil {
		t.Fatal("drop-response cancel returned a response, want transport error")
	}
	status, body = mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/alpha-pay/operations/drop-key", nil)
	if status != http.StatusOK {
		t.Fatalf("status after dropped response = %d body=%s", status, body)
	}
	dropped := decodeOperation(t, body)
	if dropped.Status != "SUCCEEDED" || dropped.ProviderReference == "" {
		t.Fatalf("dropped response operation = %+v", dropped)
	}
	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/alpha-pay/operations/cancel", cancelPayload)
	if status != http.StatusOK {
		t.Fatalf("replay after dropped response status = %d body=%s", status, body)
	}
	if replay := decodeOperation(t, body); replay.ProviderReference != dropped.ProviderReference || replay.Status != dropped.Status {
		t.Fatalf("replay = %+v, want original %+v", replay, dropped)
	}
}

func TestSimulatorFlagLatency(t *testing.T) {
	proc := startSimulator(t, "NEXO_SIMULATOR_LATENCY_MS=200")
	start := time.Now()
	status, body := mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/beta-pay/operations/authorize", authorizePayload("flag-latency-key"))
	elapsed := time.Since(start)
	if status != http.StatusOK {
		t.Fatalf("flag latency authorize status = %d body=%s", status, body)
	}
	if elapsed < 200*time.Millisecond {
		t.Fatalf("flag latency elapsed = %s, want >= 200ms", elapsed)
	}
}

func TestSimulatorIdempotencyConflictAndPersistence(t *testing.T) {
	proc := startSimulator(t)
	start := time.Now().UTC().Add(-time.Minute)

	status, body := mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/beta-pay/operations/authorize", authorizePayload("persist-key"))
	if status != http.StatusOK {
		t.Fatalf("authorize status = %d body=%s", status, body)
	}
	first := decodeOperation(t, body)
	if first.Status != "SUCCEEDED" || first.ProviderReference == "" {
		t.Fatalf("first operation = %+v", first)
	}

	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/beta-pay/operations/authorize", authorizePayload("persist-key"))
	if status != http.StatusOK {
		t.Fatalf("replay status = %d body=%s", status, body)
	}
	replay := decodeOperation(t, body)
	if replay.ProviderReference != first.ProviderReference || replay.Status != first.Status {
		t.Fatalf("replay = %+v, want %+v", replay, first)
	}

	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/beta-pay/operations/authorize", map[string]any{
		"idempotency_key": "persist-key",
		"payment_id":      "pay_test",
		"reference":       "order-1",
		"amount":          map[string]any{"minor_units": 200000, "currency": "EUR"},
	})
	if status != http.StatusConflict {
		t.Fatalf("different payload status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "IDEMPOTENCY_CONFLICT" || problem.ErrorClass != "DEFINITIVE_FAILURE" {
		t.Fatalf("conflict problem = %+v", problem)
	}

	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/beta-pay/operations/capture", map[string]any{
		"idempotency_key": "persist-key",
		"payment_id":      "pay_test",
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusConflict {
		t.Fatalf("same key different operation status = %d body=%s", status, body)
	}

	status, body = mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/beta-pay/operations/unknown-key", nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "OPERATION_NOT_FOUND" || problem.ErrorClass != "NO_EFFECT" {
		t.Fatalf("unknown problem = %+v", problem)
	}

	statementURL := proc.baseURL + "/_simulator/beta-pay/statements?from=" + start.Format(time.RFC3339) + "&to=" + time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	status, body = mustJSON(t, http.MethodGet, statementURL, nil)
	if status != http.StatusOK {
		t.Fatalf("statement status = %d body=%s", status, body)
	}
	var lines []statementLine
	if err := json.Unmarshal(body, &lines); err != nil {
		t.Fatalf("decode statement: %v body=%s", err, body)
	}
	count := 0
	for _, line := range lines {
		if line.IdempotencyKey == "persist-key" {
			count++
			if line.Operation != "AUTHORIZE" || line.Status != "SUCCEEDED" || line.Amount != 100000 || line.Currency != "EUR" || line.ProviderReference != first.ProviderReference {
				t.Fatalf("statement line = %+v", line)
			}
		}
	}
	if count != 1 {
		t.Fatalf("statement lines for persist-key = %d, want 1", count)
	}

	if err := proc.stop(); err != nil {
		t.Fatalf("simulator stop error = %v", err)
	}

	restarted := startSimulator(t)
	status, body = mustJSON(t, http.MethodGet, restarted.baseURL+"/_simulator/beta-pay/operations/persist-key", nil)
	if status != http.StatusOK {
		t.Fatalf("status after restart = %d body=%s", status, body)
	}
	if after := decodeOperation(t, body); after.ProviderReference != first.ProviderReference || after.Status != first.Status {
		t.Fatalf("operation after restart = %+v, want %+v", after, first)
	}
	status, body = mustJSON(t, http.MethodPost, restarted.baseURL+"/_simulator/beta-pay/operations/authorize", authorizePayload("persist-key"))
	if status != http.StatusOK {
		t.Fatalf("replay after restart status = %d body=%s", status, body)
	}
	if after := decodeOperation(t, body); after.ProviderReference != first.ProviderReference {
		t.Fatalf("replay after restart = %+v, want %+v", after, first)
	}

	statementURL = restarted.baseURL + "/_simulator/beta-pay/statements?from=" + start.Format(time.RFC3339) + "&to=" + time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	status, body = mustJSON(t, http.MethodGet, statementURL, nil)
	if status != http.StatusOK {
		t.Fatalf("statement after restart status = %d body=%s", status, body)
	}
	lines = nil
	if err := json.Unmarshal(body, &lines); err != nil {
		t.Fatalf("decode statement after restart: %v body=%s", err, body)
	}
	count = 0
	for _, line := range lines {
		if line.IdempotencyKey == "persist-key" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("statement lines after restart = %d, want 1", count)
	}
}

func TestSimulatorCapabilitiesAndValidation(t *testing.T) {
	proc := startSimulator(t)

	status, body := mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/gamma-pay/capabilities", nil)
	if status != http.StatusOK {
		t.Fatalf("capabilities status = %d body=%s", status, body)
	}
	var caps struct {
		ProviderID     string   `json:"provider_id"`
		Currencies     []string `json:"currencies"`
		Operations     []string `json:"operations"`
		MinAmountMinor int64    `json:"min_amount_minor"`
		MaxAmountMinor int64    `json:"max_amount_minor"`
	}
	if err := json.Unmarshal(body, &caps); err != nil {
		t.Fatalf("decode capabilities: %v body=%s", err, body)
	}
	if caps.ProviderID != "gamma-pay" || caps.MinAmountMinor <= 0 || caps.MaxAmountMinor < caps.MinAmountMinor {
		t.Fatalf("capabilities = %+v", caps)
	}
	for _, want := range []string{"AUTHORIZE", "CAPTURE", "CANCEL", "REFUND"} {
		if !contains(caps.Operations, want) {
			t.Fatalf("capabilities operations = %v, missing %s", caps.Operations, want)
		}
	}
	if !contains(caps.Currencies, "EUR") {
		t.Fatalf("capabilities currencies = %v, missing EUR", caps.Currencies)
	}

	status, body = mustJSON(t, http.MethodGet, proc.baseURL+"/_simulator/unknown-pay/capabilities", nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown provider capabilities status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "PROVIDER_NOT_FOUND" {
		t.Fatalf("unknown provider problem = %+v", problem)
	}

	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/gamma-pay/operations/authorize", map[string]any{
		"idempotency_key": "missing-payment",
		"amount":          map[string]any{"minor_units": 100000, "currency": "EUR"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("missing payment status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "INVALID_REQUEST" || problem.ErrorClass != "NO_EFFECT" {
		t.Fatalf("validation problem = %+v", problem)
	}

	status, body = mustJSON(t, http.MethodPost, proc.baseURL+"/_simulator/gamma-pay/faults", map[string]any{
		"operation": "AUTHORIZE", "mode": "UNKNOWN_MODE", "remaining": 1,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("invalid fault status = %d body=%s", status, body)
	}
	if problem := decodeError(t, body); problem.Code != "INVALID_REQUEST" {
		t.Fatalf("invalid fault problem = %+v", problem)
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}
