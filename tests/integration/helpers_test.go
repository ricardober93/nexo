package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

var (
	dbURL           string
	apiBinary       string
	workerBinary    string
	simulatorBinary string
	openAPIDoc      *openapi3.T
)

func TestMain(m *testing.M) {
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

	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve repository root:", err)
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "nexo-api-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create temp dir:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	apiBinary = filepath.Join(tmpDir, "nexo-api")
	build := exec.Command("go", "build", "-o", apiBinary, "./cmd/api")
	build.Dir = root
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build api binary:", err)
		return 1
	}

	workerBinary = filepath.Join(tmpDir, "nexo-worker")
	buildWorker := exec.Command("go", "build", "-o", workerBinary, "./cmd/worker")
	buildWorker.Dir = root
	buildWorker.Stdout = os.Stdout
	buildWorker.Stderr = os.Stderr
	if err := buildWorker.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build worker binary:", err)
		return 1
	}

	simulatorBinary = filepath.Join(tmpDir, "nexo-provider-simulator")
	buildSimulator := exec.Command("go", "build", "-o", simulatorBinary, "./cmd/provider-simulator")
	buildSimulator.Dir = root
	buildSimulator.Stdout = os.Stdout
	buildSimulator.Stderr = os.Stderr
	if err := buildSimulator.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build simulator binary:", err)
		return 1
	}

	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join(root, "contracts", "openapi", "nexo.yaml"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "load openapi contract:", err)
		return 1
	}
	if err := doc.Validate(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "validate openapi contract:", err)
		return 1
	}
	openAPIDoc = doc

	return m.Run()
}

func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(wd, "..", ".."))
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

type apiClient struct {
	baseURL  string
	token    string
	http     *http.Client
	t        *testing.T
	cmd      *exec.Cmd
	logs     *syncBuffer
	stopOnce sync.Once
}

// stop terminates the API process and waits for it to exit. It is safe to call
// multiple times.
func (c *apiClient) stop() {
	c.stopOnce.Do(func() {
		if c.cmd == nil || c.cmd.Process == nil {
			return
		}
		_ = c.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- c.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.cmd.Process.Kill()
			<-done
		}
	})
}

func startAPI(t *testing.T, tenantID string, extraEnv ...string) *apiClient {
	t.Helper()
	client := startAPIRaw(t, tenantID, extraEnv...)
	client.token = mintDevToken(t, client, tenantID)
	return client
}

func startAPIRaw(t *testing.T, tenantID string, extraEnv ...string) *apiClient {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	cmd := exec.Command(apiBinary)
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(),
		"NEXO_DATABASE_URL="+dbURL,
		"NEXO_HTTP_ADDR="+addr,
		"NEXO_AUTO_MIGRATE=true",
		"NEXO_LOG_LEVEL=error",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start api: %v", err)
	}

	client := &apiClient{
		baseURL: "http://" + addr,
		http:    &http.Client{Timeout: 10 * time.Second},
		t:       t,
		cmd:     cmd,
		logs:    out,
	}

	t.Cleanup(func() {
		client.stop()
		if t.Failed() {
			t.Logf("api logs:\n%s", out.String())
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := client.http.Get(client.baseURL + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return client
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("api not ready in time; logs:\n%s", out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func mintDevToken(t *testing.T, api *apiClient, tenantID string) string {
	t.Helper()
	resp := api.doNoAuth(http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id": tenantID,
		"subject":   "dev",
		"roles":     []string{"admin"},
	})
	if resp.Status != http.StatusOK {
		t.Fatalf("mint dev token status = %d, body=%s\nlogs:\n%s", resp.Status, resp.Body, api.logs.String())
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil || payload.Token == "" {
		t.Fatalf("decode dev token: %v body=%s", err, resp.Body)
	}
	return payload.Token
}

type workerProcess struct {
	cmd      *exec.Cmd
	logs     *syncBuffer
	done     chan error
	stopOnce sync.Once
	exitErr  error
}

func startWorker(t *testing.T, extraEnv ...string) *workerProcess {
	t.Helper()

	cmd := exec.Command(workerBinary)
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(),
		"NEXO_DATABASE_URL="+dbURL,
		"NEXO_AUTO_MIGRATE=false",
		"NEXO_LOG_LEVEL=error",
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}

	w := &workerProcess{cmd: cmd, logs: out, done: make(chan error, 1)}
	go func() { w.done <- cmd.Wait() }()

	t.Cleanup(func() {
		_ = w.stop()
		if t.Failed() {
			t.Logf("worker logs:\n%s", out.String())
		}
	})
	return w
}

// stop terminates the worker with SIGTERM and waits for it to exit. It is safe
// to call multiple times and returns the exit error of the first stop.
func (w *workerProcess) stop() error {
	w.stopOnce.Do(func() {
		if w.cmd.Process == nil {
			return
		}
		_ = w.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case w.exitErr = <-w.done:
		case <-time.After(5 * time.Second):
			_ = w.cmd.Process.Kill()
			w.exitErr = <-w.done
		}
	})
	return w.exitErr
}

func uniqueTenantID(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate tenant id: %v", err)
	}
	return "ten_" + hex.EncodeToString(b[:])
}

func seedTenant(t *testing.T, tenantID string) string {
	t.Helper()
	merchantID := "mer_" + strings.TrimPrefix(tenantID, "ten_")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx,
		`INSERT INTO identity_tenants (id, name) VALUES ($1, $1) ON CONFLICT (id) DO NOTHING`, tenantID); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO identity_merchants (id, tenant_id, name) VALUES ($1, $2, $1) ON CONFLICT (tenant_id, id) DO NOTHING`, merchantID, tenantID); err != nil {
		t.Fatalf("seed merchant: %v", err)
	}
	return merchantID
}

type apiResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

func (c *apiClient) do(method, path string, body any) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, c.token, nil)
}

func (c *apiClient) doNoAuth(method, path string, body any) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, "", nil)
}

func (c *apiClient) doWithToken(method, path string, body any, token string) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, token, nil)
}

func (c *apiClient) doIdempotent(method, path string, body any, key string) apiResponse {
	c.t.Helper()
	return c.doRequest(method, path, body, c.token, map[string]string{"Idempotency-Key": key})
}

func (c *apiClient) doRequest(method, path string, body any, token string, headers map[string]string) apiResponse {
	c.t.Helper()

	rawBody, hasBody, err := encodeRequestBody(body)
	if err != nil {
		c.t.Fatalf("marshal request body: %v", err)
	}
	var reader io.Reader
	if hasBody {
		reader = bytes.NewReader(rawBody)
	}

	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		c.t.Fatalf("new request: %v", err)
	}
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("read response body: %v", err)
	}
	return apiResponse{Status: resp.StatusCode, Header: resp.Header, Body: raw}
}

func encodeRequestBody(body any) ([]byte, bool, error) {
	if body == nil {
		return nil, false, nil
	}
	if raw, ok := body.(string); ok {
		return []byte(raw), true, nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

// newKey returns a fresh random idempotency key with the given prefix.
func newKey(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("generate idempotency key: %v", err))
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

type moneyDTO struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

type paymentDTO struct {
	ID             string    `json:"id"`
	MerchantID     string    `json:"merchant_id"`
	Amount         moneyDTO  `json:"amount"`
	Status         string    `json:"status"`
	CapturedAmount moneyDTO  `json:"captured_amount"`
	RefundedAmount moneyDTO  `json:"refunded_amount"`
	Reference      string    `json:"reference"`
	Version        int64     `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type attemptDTO struct {
	ID                string    `json:"id"`
	PaymentID         string    `json:"payment_id"`
	ProviderID        string    `json:"provider_id"`
	Operation         string    `json:"operation"`
	Status            string    `json:"status"`
	ProviderReference string    `json:"provider_reference"`
	FailureClass      string    `json:"failure_class"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type attemptsPageDTO struct {
	Data       []attemptDTO `json:"data"`
	NextCursor string       `json:"next_cursor"`
}

type problemDTO struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
	Code     string `json:"code"`
}

func decodePayment(t *testing.T, resp apiResponse) paymentDTO {
	t.Helper()
	var p paymentDTO
	if err := json.Unmarshal(resp.Body, &p); err != nil {
		t.Fatalf("decode payment: %v; body=%s", err, resp.Body)
	}
	return p
}

func decodeAttemptsPage(t *testing.T, resp apiResponse) attemptsPageDTO {
	t.Helper()
	var page attemptsPageDTO
	if err := json.Unmarshal(resp.Body, &page); err != nil {
		t.Fatalf("decode attempts page: %v; body=%s", err, resp.Body)
	}
	return page
}

func decodeProblem(t *testing.T, resp apiResponse) problemDTO {
	t.Helper()
	var p problemDTO
	if err := json.Unmarshal(resp.Body, &p); err != nil {
		t.Fatalf("decode problem: %v; body=%s", err, resp.Body)
	}
	return p
}

func validateResponse(t *testing.T, method, pathTemplate string, resp apiResponse) {
	t.Helper()

	pathItem := openAPIDoc.Paths.Find(pathTemplate)
	if pathItem == nil {
		t.Fatalf("openapi: path %s is not documented", pathTemplate)
	}
	var op *openapi3.Operation
	switch method {
	case http.MethodGet:
		op = pathItem.Get
	case http.MethodPost:
		op = pathItem.Post
	case http.MethodPatch:
		op = pathItem.Patch
	case http.MethodPut:
		op = pathItem.Put
	case http.MethodDelete:
		op = pathItem.Delete
	}
	if op == nil {
		t.Fatalf("openapi: %s %s is not documented", method, pathTemplate)
	}

	statusKey := strconv.Itoa(resp.Status)
	responseRef := op.Responses.Value(statusKey)
	if responseRef == nil || responseRef.Value == nil {
		t.Fatalf("openapi: %s %s response %d is not documented", method, pathTemplate, resp.Status)
	}

	contentType := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	mediaType := responseRef.Value.Content.Get(contentType)
	if mediaType == nil || mediaType.Schema == nil || mediaType.Schema.Value == nil {
		t.Fatalf("openapi: %s %s response %d has no schema for %q", method, pathTemplate, resp.Status, contentType)
	}

	var value any
	if err := json.Unmarshal(resp.Body, &value); err != nil {
		t.Fatalf("decode body for openapi validation: %v; body=%s", err, resp.Body)
	}
	if err := mediaType.Schema.Value.VisitJSON(value); err != nil {
		t.Fatalf("response does not match OpenAPI for %s %s %d: %v\nbody: %s", method, pathTemplate, resp.Status, err, resp.Body)
	}
}

func createPayment(t *testing.T, api *apiClient, merchantID string, minorUnits int64, currency, reference string) paymentDTO {
	t.Helper()
	resp := api.doIdempotent(http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": merchantID,
		"amount":      map[string]any{"minor_units": minorUnits, "currency": currency},
		"reference":   reference,
	}, newKey("create"))
	if resp.Status != http.StatusCreated {
		t.Fatalf("create payment status = %d, body=%s", resp.Status, resp.Body)
	}
	validateResponse(t, http.MethodPost, "/v1/payments", resp)
	return decodePayment(t, resp)
}

func countPayments(t *testing.T, tenantID string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM payments_payment_intents WHERE tenant_id = $1`, tenantID).Scan(&count); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	return count
}

func scalarInt(t *testing.T, query string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	var value int
	if err := pool.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

func scalarString(t *testing.T, query string, args ...any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	var value string
	if err := pool.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

func execSQL(t *testing.T, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

type requestSpec struct {
	method  string
	path    string
	body    any
	headers map[string]string
}

type concurrentResult struct {
	resp apiResponse
	err  error
}

func doConcurrently(api *apiClient, requests []requestSpec) []concurrentResult {
	results := make([]concurrentResult, len(requests))
	var wg sync.WaitGroup
	for i, spec := range requests {
		wg.Add(1)
		go func(i int, spec requestSpec) {
			defer wg.Done()
			rawBody, hasBody, err := encodeRequestBody(spec.body)
			if err != nil {
				results[i] = concurrentResult{err: err}
				return
			}
			var reader io.Reader
			if hasBody {
				reader = bytes.NewReader(rawBody)
			}
			req, err := http.NewRequest(spec.method, api.baseURL+spec.path, reader)
			if err != nil {
				results[i] = concurrentResult{err: err}
				return
			}
			if hasBody {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Authorization", "Bearer "+api.token)
			for name, value := range spec.headers {
				req.Header.Set(name, value)
			}
			resp, err := api.http.Do(req)
			if err != nil {
				results[i] = concurrentResult{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				results[i] = concurrentResult{err: err}
				return
			}
			results[i] = concurrentResult{resp: apiResponse{Status: resp.StatusCode, Header: resp.Header, Body: raw}}
		}(i, spec)
	}
	wg.Wait()
	return results
}

func insertAttempt(t *testing.T, tenantID, paymentID, attemptID string, createdAt time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	_, err = pool.Exec(ctx, `
		INSERT INTO payments_attempts (
			id, tenant_id, payment_id, provider_id, operation, status,
			provider_reference, failure_class, created_at, updated_at
		) VALUES ($1, $2, $3, 'stub', 'AUTHORIZE', 'SUCCEEDED', 'stub_extra', '', $4, $4)`,
		attemptID, tenantID, paymentID, createdAt,
	)
	if err != nil {
		t.Fatalf("insert attempt: %v", err)
	}
}
