//go:build chaos

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/segmentio/kafka-go"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Options configures the chaos environment.
type Options struct {
	AllowExternal bool
}

// Env is an isolated local chaos environment with PostgreSQL, Kafka,
// Toxiproxy, provider simulators, the API and a worker.
type Env struct {
	APIURL       string
	Providers    map[string]string
	ToxiproxyURL string
	KafkaBroker  string
	DBURL        string

	KafkaBrokers []string
	SimulatorURL string
	Token        string
	TenantID     string
	MerchantID   string

	t         *testing.T
	startedAt time.Time
	adminHTTP *http.Client
	http      *http.Client

	kafkaContainer testcontainers.Container
	toxiproxy      testcontainers.Container
	kafkaProxyName string

	processesMu sync.Mutex
	processes   map[string]*managedProcess
	allLogs     map[string]*syncBuffer
	workerSpecs map[string]workerSpec
}

type managedProcess struct {
	cmd  *exec.Cmd
	logs *syncBuffer
	done chan struct{}
}

func (p *managedProcess) stop() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

type workerSpec struct {
	binary     string
	env        []string
	healthAddr string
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

// Start launches an ephemeral local chaos environment and registers cleanup.
func Start(t *testing.T, opts Options) *Env {
	t.Helper()
	ctx := context.Background()
	env := &Env{
		Providers:   make(map[string]string),
		t:           t,
		startedAt:   time.Now().UTC(),
		adminHTTP:   &http.Client{Timeout: 10 * time.Second},
		http:        &http.Client{Timeout: 15 * time.Second},
		processes:   make(map[string]*managedProcess),
		allLogs:     make(map[string]*syncBuffer),
		workerSpecs: make(map[string]workerSpec),
		TenantID:    "ten_dev",
		MerchantID:  "mer_dev",
	}

	postgres, err := tcpostgres.Run(ctx, "postgres:17-alpine",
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
		t.Fatalf("chaos: start postgres: %v", err)
	}
	testcontainers.CleanupContainer(t, postgres)
	env.DBURL, err = postgres.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("chaos: resolve database url: %v", err)
	}
	env.validateDestination(opts, env.DBURL, "database")

	toxiproxy, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "ghcr.io/shopify/toxiproxy:2.9.0",
			ExposedPorts: []string{"8474/tcp", "20000/tcp", "20001/tcp", "20002/tcp", "20003/tcp"},
			WaitingFor:   wait.ForListeningPort("8474/tcp").WithStartupTimeout(60 * time.Second),
			HostConfigModifier: func(hc *container.HostConfig) {
				if runtime.GOOS == "linux" {
					hc.ExtraHosts = append(hc.ExtraHosts, "host.docker.internal:host-gateway")
				}
			},
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("chaos: start toxiproxy: %v", err)
	}
	testcontainers.CleanupContainer(t, toxiproxy)
	env.toxiproxy = toxiproxy
	adminPort, err := toxiproxy.MappedPort(ctx, "8474/tcp")
	if err != nil {
		t.Fatalf("chaos: resolve toxiproxy admin port: %v", err)
	}
	env.ToxiproxyURL = "http://127.0.0.1:" + adminPort.Port()
	env.validateDestination(opts, env.ToxiproxyURL, "toxiproxy")

	root, err := repoRoot()
	if err != nil {
		t.Fatalf("chaos: resolve repository root: %v", err)
	}
	binDir := t.TempDir()
	apiBinary := filepath.Join(binDir, "nexo-api")
	workerBinary := filepath.Join(binDir, "nexo-worker")
	simulatorBinary := filepath.Join(binDir, "nexo-provider-simulator")
	for _, build := range []struct {
		name string
		pkg  string
		out  string
	}{
		{"api", "./cmd/api", apiBinary},
		{"worker", "./cmd/worker", workerBinary},
		{"simulator", "./cmd/provider-simulator", simulatorBinary},
	} {
		cmd := exec.Command("go", "build", "-o", build.out, build.pkg)
		cmd.Dir = root
		if output, buildErr := cmd.CombinedOutput(); buildErr != nil {
			t.Fatalf("chaos: build %s: %v\n%s", build.name, buildErr, output)
		}
	}

	simPort, err := freePort()
	if err != nil {
		t.Fatalf("chaos: reserve simulator port: %v", err)
	}
	env.SimulatorURL = "http://127.0.0.1:" + simPort

	providerIDs := []string{"alpha-pay", "beta-pay", "gamma-pay"}
	for i, providerID := range providerIDs {
		internalPort := 20000 + i
		upstream := "host.docker.internal:" + simPort
		env.validateDestination(opts, upstream, "toxiproxy upstream")
		if err := env.createProxy(ctx, providerID, fmt.Sprintf("0.0.0.0:%d", internalPort), upstream); err != nil {
			t.Fatalf("chaos: create toxiproxy proxy %s: %v", providerID, err)
		}
		mapped, err := toxiproxy.MappedPort(ctx, fmt.Sprintf("%d/tcp", internalPort))
		if err != nil {
			t.Fatalf("chaos: resolve toxiproxy proxy port %s: %v", providerID, err)
		}
		proxyURL := "http://127.0.0.1:" + mapped.Port()
		env.validateDestination(opts, proxyURL, "provider proxy")
		env.Providers[providerID] = proxyURL
	}

	kafkaHostPort, err := freePort()
	if err != nil {
		t.Fatalf("chaos: reserve kafka host port: %v", err)
	}
	kafkaProxyPort, err := toxiproxy.MappedPort(ctx, "20003/tcp")
	if err != nil {
		t.Fatalf("chaos: resolve kafka proxy port: %v", err)
	}
	kafkaProxyAddr := "127.0.0.1:" + kafkaProxyPort.Port()
	env.validateDestination(opts, kafkaProxyAddr, "kafka proxy")
	env.KafkaBroker = kafkaProxyAddr
	env.KafkaBrokers = []string{kafkaProxyAddr}
	kafkaUpstream := "host.docker.internal:" + kafkaHostPort
	env.validateDestination(opts, kafkaUpstream, "kafka upstream")
	if err := env.createProxy(ctx, "kafka", "0.0.0.0:20003", kafkaUpstream); err != nil {
		t.Fatalf("chaos: create toxiproxy kafka proxy: %v", err)
	}
	env.kafkaProxyName = "kafka"
	kafkaContainer, err := startKafkaContainer(ctx, kafkaHostPort, kafkaProxyPort.Port())
	if err != nil {
		t.Fatalf("chaos: start kafka: %v", err)
	}
	testcontainers.CleanupContainer(t, kafkaContainer)
	env.kafkaContainer = kafkaContainer
	createTopics(t, env.KafkaBrokers)

	providersJSON := providersConfig(env.Providers, 400*time.Millisecond)
	apiPort, err := freePort()
	if err != nil {
		t.Fatalf("chaos: reserve api port: %v", err)
	}
	apiAddr := "127.0.0.1:" + apiPort
	apiEnv := []string{
		"NEXO_DATABASE_URL=" + env.DBURL,
		"NEXO_HTTP_ADDR=" + apiAddr,
		"NEXO_AUTO_MIGRATE=true",
		"NEXO_AUTH_DEV_MODE=true",
		"NEXO_LOG_LEVEL=error",
		"NEXO_PROVIDERS=" + providersJSON,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
		"NEXO_WEBHOOK_ALLOW_PRIVATE=true",
		"NEXO_RATE_LIMIT_TENANT_REQUESTS=100000",
	}
	env.startProcess("api", apiBinary, apiEnv)
	env.APIURL = "http://" + apiAddr
	waitHTTP(t, env.http, env.APIURL+"/readyz", 30*time.Second, "api ready")

	simEnv := []string{
		"NEXO_DATABASE_URL=" + env.DBURL,
		"NEXO_SIMULATOR_ADDR=:" + simPort,
		"NEXO_SIMULATOR_AUTO_MIGRATE=false",
		"NEXO_LOG_LEVEL=error",
		"NEXO_SIMULATOR_PROVIDERS=alpha-pay,beta-pay,gamma-pay",
	}
	env.startProcess("simulator", simulatorBinary, simEnv)
	waitHTTP(t, env.http, env.SimulatorURL+"/readyz", 30*time.Second, "simulator ready")

	workerPort, err := freePort()
	if err != nil {
		t.Fatalf("chaos: reserve worker metrics port: %v", err)
	}
	workerAddr := "127.0.0.1:" + workerPort
	workerEnv := []string{
		"NEXO_DATABASE_URL=" + env.DBURL,
		"NEXO_AUTO_MIGRATE=false",
		"NEXO_LOG_LEVEL=error",
		"NEXO_PROVIDERS=" + providersJSON,
		"NEXO_DEFAULT_PROVIDER_ID=alpha-pay",
		"NEXO_PROVIDER_RETRY_MAX_ATTEMPTS=1",
		"NEXO_ROUTING_BREAKER_FAILURES=100",
		"NEXO_KAFKA_BROKERS=" + env.KafkaBroker,
		"NEXO_EVENT_CONSUMERS=payment-projection,webhook-dispatcher",
		"NEXO_OUTBOX_RELAY_INTERVAL_MS=100",
		"NEXO_OUTBOX_RELAY_BASE_BACKOFF_MS=50",
		"NEXO_OUTBOX_RELAY_MAX_BACKOFF_MS=200",
		"NEXO_RECOVERY_INTERVAL_MS=100",
		"NEXO_RECONCILIATION_INTERVAL_MS=100",
		"NEXO_WEBHOOK_ALLOW_PRIVATE=true",
		"NEXO_WEBHOOK_DISPATCH_INTERVAL_MS=100",
		"NEXO_WEBHOOK_BASE_BACKOFF_MS=200",
		"NEXO_WEBHOOK_MAX_BACKOFF_MS=1000",
		"NEXO_WORKER_METRICS_ADDR=" + workerAddr,
		"NEXO_SHUTDOWN_TIMEOUT_MS=5000",
	}
	env.startWorker("worker", workerBinary, workerEnv, workerAddr)
	waitHTTP(t, env.http, "http://"+workerAddr+"/healthz", 30*time.Second, "worker ready")

	t.Cleanup(func() {
		env.stopAllProcesses()
		if t.Failed() {
			env.logProcessOutputs()
		}
	})

	env.Token = env.mintToken(t)
	return env
}

func (e *Env) validateDestination(opts Options, raw, label string) {
	e.t.Helper()
	if err := ValidateDestination(raw, opts.AllowExternal); err != nil {
		e.t.Fatalf("chaos: %s %s rejected: %v", label, raw, err)
	}
}

func (e *Env) startProcess(name, binary string, env []string) *managedProcess {
	e.t.Helper()
	cmd := exec.Command(binary)
	out := &syncBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("chaos: start %s: %v", name, err)
	}
	proc := &managedProcess{cmd: cmd, logs: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(proc.done)
	}()
	e.processesMu.Lock()
	e.processes[name] = proc
	e.allLogs[name] = out
	e.processesMu.Unlock()
	return proc
}

func (e *Env) startWorker(name, binary string, env []string, healthAddr string) {
	e.t.Helper()
	e.processesMu.Lock()
	e.workerSpecs[name] = workerSpec{binary: binary, env: append([]string(nil), env...), healthAddr: healthAddr}
	e.processesMu.Unlock()
	e.startProcess(name, binary, env)
	waitHTTP(e.t, e.http, "http://"+healthAddr+"/healthz", 30*time.Second, name+" ready")
}

func (e *Env) stopAllProcesses() {
	e.processesMu.Lock()
	names := make([]string, 0, len(e.processes))
	for name := range e.processes {
		names = append(names, name)
	}
	e.processesMu.Unlock()
	for _, name := range names {
		e.stopProcess(name)
	}
}

func (e *Env) stopProcess(name string) {
	e.processesMu.Lock()
	proc := e.processes[name]
	delete(e.processes, name)
	e.processesMu.Unlock()
	proc.stop()
}

func (e *Env) logProcessOutputs() {
	e.processesMu.Lock()
	logs := make(map[string]*syncBuffer, len(e.allLogs))
	for name, buffer := range e.allLogs {
		logs[name] = buffer
	}
	e.processesMu.Unlock()
	for name, buffer := range logs {
		e.t.Logf("chaos %s logs:\n%s", name, buffer.String())
	}
}

func (e *Env) mintToken(t *testing.T) string {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/_dev/tokens", map[string]any{
		"tenant_id":   e.TenantID,
		"merchant_id": e.MerchantID,
		"subject":     "chaos-admin",
		"roles":       []string{"admin"},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("chaos: mint dev token status=%d body=%s", status, raw)
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Token == "" {
		t.Fatalf("chaos: decode dev token: %v body=%s", err, raw)
	}
	return payload.Token
}

func (e *Env) createProxy(ctx context.Context, name, listen, upstream string) error {
	body, _ := json.Marshal(map[string]any{
		"name":     name,
		"listen":   listen,
		"upstream": upstream,
		"enabled":  true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.ToxiproxyURL+"/proxies", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.adminHTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d body=%s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func startKafkaContainer(ctx context.Context, hostPort, advertisedProxyPort string) (testcontainers.Container, error) {
	port := network.MustParsePort("9093/tcp")
	script := `#!/bin/bash
source /etc/confluent/docker/bash-config
echo Starting Kafka KRaft mode
sed -i '/KAFKA_ZOOKEEPER_CONNECT/d' /etc/confluent/docker/configure
echo 'kafka-storage format --ignore-formatted -t "$(kafka-storage random-uuid)" -c /etc/kafka/kafka.properties' >> /etc/confluent/docker/configure
echo '' > /etc/confluent/docker/ensure
/etc/confluent/docker/configure
/etc/confluent/docker/launch`
	return testcontainers.Run(ctx, "confluentinc/confluent-local:7.5.0",
		testcontainers.WithExposedPorts("9093/tcp"),
		testcontainers.WithEntrypoint("sh"),
		testcontainers.WithCmd("-c", "while [ ! -f /usr/sbin/testcontainers_start.sh ]; do sleep 0.1; done; bash /usr/sbin/testcontainers_start.sh"),
		testcontainers.WithEnv(map[string]string{
			"CLUSTER_ID":                                     "nexo-chaos",
			"KAFKA_LISTENERS":                                "PLAINTEXT://0.0.0.0:9093,BROKER://0.0.0.0:9092,CONTROLLER://0.0.0.0:9094",
			"KAFKA_ADVERTISED_LISTENERS":                     "PLAINTEXT://127.0.0.1:" + advertisedProxyPort + ",BROKER://localhost:9092",
			"KAFKA_REST_BOOTSTRAP_SERVERS":                   "PLAINTEXT://0.0.0.0:9093,BROKER://0.0.0.0:9092,CONTROLLER://0.0.0.0:9094",
			"KAFKA_LISTENER_SECURITY_PROTOCOL_MAP":           "BROKER:PLAINTEXT,PLAINTEXT:PLAINTEXT,CONTROLLER:PLAINTEXT",
			"KAFKA_INTER_BROKER_LISTENER_NAME":               "BROKER",
			"KAFKA_CONTROLLER_LISTENER_NAMES":                "CONTROLLER",
			"KAFKA_CONTROLLER_QUORUM_VOTERS":                 "1@localhost:9094",
			"KAFKA_BROKER_ID":                                "1",
			"KAFKA_NODE_ID":                                  "1",
			"KAFKA_PROCESS_ROLES":                            "broker,controller",
			"KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR":         "1",
			"KAFKA_OFFSETS_TOPIC_NUM_PARTITIONS":             "1",
			"KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR": "1",
			"KAFKA_TRANSACTION_STATE_LOG_MIN_ISR":            "1",
			"KAFKA_LOG_FLUSH_INTERVAL_MESSAGES":              strconv.Itoa(math.MaxInt),
			"KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS":         "0",
		}),
		testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			hc.PortBindings = network.PortMap{
				port: {{HostPort: hostPort}},
			}
		}),
		testcontainers.WithLifecycleHooks(testcontainers.ContainerLifecycleHooks{
			PostStarts: []testcontainers.ContainerHook{
				func(ctx context.Context, c testcontainers.Container) error {
					if err := c.CopyToContainer(ctx, []byte(script), "/usr/sbin/testcontainers_start.sh", 0o755); err != nil {
						return fmt.Errorf("copy kafka starter script: %w", err)
					}
					return wait.ForLog(".*Transitioning from RECOVERY to RUNNING.*").AsRegexp().WaitUntilReady(ctx, c)
				},
			},
		}),
	)
}

// CutProviderResponse delays provider responses beyond the API deadline so the
// request reaches the provider but the API observes a timeout.
func (e *Env) CutProviderResponse(provider string, latency time.Duration) {
	e.t.Helper()
	e.removeToxic(provider, "cut-response")
	body, _ := json.Marshal(map[string]any{
		"name":   "cut-response",
		"type":   "latency",
		"stream": "downstream",
		"attributes": map[string]any{
			"latency": latency.Milliseconds(),
			"jitter":  0,
		},
	})
	req, err := http.NewRequest(http.MethodPost, e.ToxiproxyURL+"/proxies/"+provider+"/toxics", bytes.NewReader(body))
	if err != nil {
		e.t.Fatalf("chaos: create latency toxic: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.adminHTTP.Do(req)
	if err != nil {
		e.t.Fatalf("chaos: create latency toxic for %s: %v", provider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("chaos: create latency toxic for %s status=%d body=%s", provider, resp.StatusCode, raw)
	}
}

// RestoreProviderResponse removes the injected response latency.
func (e *Env) RestoreProviderResponse(provider string) {
	e.t.Helper()
	e.removeToxic(provider, "cut-response")
}

func (e *Env) removeToxic(provider, name string) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodDelete, e.ToxiproxyURL+"/proxies/"+provider+"/toxics/"+name, nil)
	if err != nil {
		e.t.Fatalf("chaos: build toxic delete: %v", err)
	}
	resp, err := e.adminHTTP.Do(req)
	if err != nil {
		e.t.Fatalf("chaos: delete toxic %s/%s: %v", provider, name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		e.t.Fatalf("chaos: delete toxic %s/%s status=%d", provider, name, resp.StatusCode)
	}
}

// StopKafka disables the Toxiproxy Kafka proxy to simulate a broker outage
// between workers and Kafka.
func (e *Env) StopKafka(t *testing.T) {
	t.Helper()
	e.setProxyEnabled(t, e.kafkaProxyName, false)
}

// StartKafka re-enables the Toxiproxy Kafka proxy and waits for the broker.
func (e *Env) StartKafka(t *testing.T) {
	t.Helper()
	e.setProxyEnabled(t, e.kafkaProxyName, true)
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		dialCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, err := kafka.DialContext(dialCtx, "tcp", e.KafkaBrokers[0])
		cancel()
		if err == nil {
			_, err = conn.ReadPartitions()
			_ = conn.Close()
			if err == nil {
				return
			}
		}
		lastErr = err
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("chaos: kafka did not become ready: %v", lastErr)
}

func (e *Env) setProxyEnabled(t *testing.T, name string, enabled bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"enabled": enabled})
	req, err := http.NewRequest(http.MethodPost, e.ToxiproxyURL+"/proxies/"+name, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("chaos: build proxy update: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.adminHTTP.Do(req)
	if err != nil {
		t.Fatalf("chaos: update proxy %s enabled=%v: %v", name, enabled, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chaos: update proxy %s enabled=%v status=%d body=%s", name, enabled, resp.StatusCode, raw)
	}
}

// RestartWorker stops and starts a named worker preserving its environment.
func (e *Env) RestartWorker(t *testing.T, name string) {
	t.Helper()
	e.processesMu.Lock()
	spec, ok := e.workerSpecs[name]
	e.processesMu.Unlock()
	if !ok {
		t.Fatalf("chaos: unknown worker %q", name)
	}
	e.stopProcess(name)
	e.startProcess(name, spec.binary, spec.env)
	waitHTTP(t, e.http, "http://"+spec.healthAddr+"/healthz", 30*time.Second, name+" restarted")
}

// AssertFinancialInvariants verifies the financial invariants and fails the
// test with diagnostic evidence when any invariant is violated.
func (e *Env) AssertFinancialInvariants(t *testing.T) InvariantReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	report := VerifyFinancialInvariants(ctx, InvariantOptions{
		APIURL:     e.APIURL,
		Token:      e.Token,
		Providers:  e.Providers,
		HTTPClient: e.http,
		From:       e.startedAt.Add(-time.Hour),
		To:         time.Now().UTC().Add(time.Hour),
	})
	if !report.OK() {
		raw, _ := json.MarshalIndent(report, "", "  ")
		evidencePath := filepath.Join(t.TempDir(), "invariant-report.json")
		_ = os.WriteFile(evidencePath, raw, 0o600)
		t.Fatalf("chaos: financial invariants violated (evidence: %s):\n%s", evidencePath, raw)
	}
	return report
}

// Environment returns a compact description of the host and Docker versions
// used by the experiment.
func (e *Env) Environment() string {
	dockerVersion := "desconocida"
	if out, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").Output(); err == nil {
		if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
			dockerVersion = trimmed
		}
	}
	return fmt.Sprintf("os=%s arch=%s go=%s docker=%s cpus=%d", runtime.GOOS, runtime.GOARCH, runtime.Version(), dockerVersion, runtime.NumCPU())
}

// Do performs an API request with the admin token and optional idempotency
// key, returning status and body.
func (e *Env) Do(t *testing.T, method, path string, body any, idempotencyKey string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("chaos: marshal request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.APIURL+path, reader)
	if err != nil {
		t.Fatalf("chaos: new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if e.Token != "" {
		req.Header.Set("Authorization", "Bearer "+e.Token)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := e.http.Do(req)
	if err != nil {
		t.Fatalf("chaos: %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("chaos: read response body: %v", err)
	}
	return resp.StatusCode, raw
}

// Money is a minor-unit amount with ISO 4217 currency.
type Money struct {
	MinorUnits int64  `json:"minor_units"`
	Currency   string `json:"currency"`
}

// Payment is the public payment projection returned by the API.
type Payment struct {
	ID             string `json:"id"`
	MerchantID     string `json:"merchant_id"`
	Amount         Money  `json:"amount"`
	Status         string `json:"status"`
	CapturedAmount Money  `json:"captured_amount"`
	RefundedAmount Money  `json:"refunded_amount"`
	Reference      string `json:"reference"`
}

// CreatePayment creates a payment in the development tenant.
func (e *Env) CreatePayment(t *testing.T, minorUnits int64, currency, reference string) Payment {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/v1/payments", map[string]any{
		"merchant_id": e.MerchantID,
		"amount":      map[string]any{"minor_units": minorUnits, "currency": currency},
		"reference":   reference,
	}, newKey("chaos-create"))
	if status != http.StatusCreated {
		t.Fatalf("chaos: create payment status=%d body=%s", status, raw)
	}
	var payment Payment
	if err := json.Unmarshal(raw, &payment); err != nil {
		t.Fatalf("chaos: decode payment: %v body=%s", err, raw)
	}
	return payment
}

// AuthorizePayment calls authorize with an idempotency key.
func (e *Env) AuthorizePayment(t *testing.T, paymentID, idempotencyKey string) (int, Payment, []byte) {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/v1/payments/"+paymentID+"/authorize", nil, idempotencyKey)
	var payment Payment
	if status == http.StatusOK || status == http.StatusAccepted {
		_ = json.Unmarshal(raw, &payment)
	}
	return status, payment, raw
}

// CapturePayment calls capture for a payment.
func (e *Env) CapturePayment(t *testing.T, paymentID string) (int, Payment, []byte) {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/v1/payments/"+paymentID+"/capture", nil, "")
	var payment Payment
	if status == http.StatusOK || status == http.StatusAccepted {
		_ = json.Unmarshal(raw, &payment)
	}
	return status, payment, raw
}

// GetPayment fetches a payment by id.
func (e *Env) GetPayment(t *testing.T, paymentID string) Payment {
	t.Helper()
	status, raw := e.Do(t, http.MethodGet, "/v1/payments/"+paymentID, nil, "")
	if status != http.StatusOK {
		t.Fatalf("chaos: get payment status=%d body=%s", status, raw)
	}
	var payment Payment
	if err := json.Unmarshal(raw, &payment); err != nil {
		t.Fatalf("chaos: decode payment: %v body=%s", err, raw)
	}
	return payment
}

// WaitForPaymentStatus polls until the payment reaches want and returns the
// elapsed time since start.
func (e *Env) WaitForPaymentStatus(t *testing.T, paymentID, want string, timeout time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	deadline := start.Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		status, raw := e.Do(t, http.MethodGet, "/v1/payments/"+paymentID, nil, "")
		if status == http.StatusOK {
			var payment Payment
			if err := json.Unmarshal(raw, &payment); err == nil {
				last = payment.Status
				if payment.Status == want {
					return time.Since(start)
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("chaos: payment %s status=%s, want %s within %s", paymentID, last, want, timeout)
	return 0
}

// StartReconciliationRun creates a reconciliation run for the provider period
// and returns the run id.
func (e *Env) StartReconciliationRun(t *testing.T, providerID string, from, to time.Time) string {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/v1/reconciliation/runs", map[string]any{
		"provider_id":  providerID,
		"period_start": from.UTC().Format(time.RFC3339Nano),
		"period_end":   to.UTC().Format(time.RFC3339Nano),
	}, "")
	if status != http.StatusAccepted {
		t.Fatalf("chaos: start reconciliation run status=%d body=%s", status, raw)
	}
	var run struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &run); err != nil || run.ID == "" {
		t.Fatalf("chaos: decode reconciliation run: %v body=%s", err, raw)
	}
	return run.ID
}

// WaitForReconciliationRun polls until the run reaches want.
func (e *Env) WaitForReconciliationRun(t *testing.T, runID, want string, timeout time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	deadline := start.Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		status, raw := e.Do(t, http.MethodGet, "/v1/reconciliation/runs/"+runID, nil, "")
		if status == http.StatusOK {
			var run struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			}
			if err := json.Unmarshal(raw, &run); err == nil {
				last = run.Status
				if run.Status == want {
					return time.Since(start)
				}
				if run.Status == "FAILED" && want != "FAILED" {
					t.Fatalf("chaos: reconciliation run %s failed: %s", runID, run.Error)
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("chaos: reconciliation run %s status=%s, want %s within %s", runID, last, want, timeout)
	return 0
}

// RegisterWebhookEndpoint registers a webhook endpoint and returns its id.
func (e *Env) RegisterWebhookEndpoint(t *testing.T, targetURL string, eventTypes []string) string {
	t.Helper()
	status, raw := e.Do(t, http.MethodPost, "/v1/webhooks/endpoints", map[string]any{
		"url":         targetURL,
		"event_types": eventTypes,
	}, "")
	if status != http.StatusCreated {
		t.Fatalf("chaos: register webhook endpoint status=%d body=%s", status, raw)
	}
	var payload struct {
		Endpoint struct {
			ID string `json:"id"`
		} `json:"endpoint"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Endpoint.ID == "" {
		t.Fatalf("chaos: decode webhook endpoint: %v body=%s", err, raw)
	}
	return payload.Endpoint.ID
}

// Delivery is one webhook delivery returned by the API.
type Delivery struct {
	ID             string `json:"id"`
	EndpointID     string `json:"endpoint_id"`
	EventID        string `json:"event_id"`
	EventType      string `json:"event_type"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	LastStatusCode int    `json:"last_status_code"`
}

// ListDeliveries lists webhook deliveries for an endpoint.
func (e *Env) ListDeliveries(t *testing.T, endpointID string) []Delivery {
	t.Helper()
	status, raw := e.Do(t, http.MethodGet, "/v1/webhooks/deliveries?endpoint_id="+endpointID+"&limit=100", nil, "")
	if status != http.StatusOK {
		t.Fatalf("chaos: list deliveries status=%d body=%s", status, raw)
	}
	var page struct {
		Data []Delivery `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("chaos: decode deliveries: %v body=%s", err, raw)
	}
	return page.Data
}

func providersConfig(providers map[string]string, timeout time.Duration) string {
	ids := []string{"alpha-pay", "beta-pay", "gamma-pay"}
	configs := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		baseURL, ok := providers[id]
		if !ok {
			continue
		}
		configs = append(configs, map[string]any{
			"id":         id,
			"base_url":   baseURL,
			"timeout_ms": timeout.Milliseconds(),
			"capabilities": map[string]any{
				"currencies":       []string{"EUR", "USD"},
				"operations":       []string{"AUTHORIZE", "CAPTURE", "CANCEL", "REFUND"},
				"min_amount_minor": 1,
				"max_amount_minor": int64(1_000_000_000_000),
			},
		})
	}
	raw, _ := json.Marshal(configs)
	return string(raw)
}

func createTopics(t *testing.T, brokers []string) {
	t.Helper()
	conn, err := kafka.Dial("tcp", brokers[0])
	if err != nil {
		t.Fatalf("chaos: dial kafka: %v", err)
	}
	defer func() { _ = conn.Close() }()
	eventTypes := []string{
		"payment.authorized.v1",
		"payment.captured.v1",
		"payment.failed.v1",
		"payment.canceled.v1",
		"payment.refunded.v1",
		"payment.partially_refunded.v1",
	}
	configs := make([]kafka.TopicConfig, 0, len(eventTypes))
	for _, eventType := range eventTypes {
		configs = append(configs, kafka.TopicConfig{
			Topic:             "nexo." + eventType,
			NumPartitions:     1,
			ReplicationFactor: 1,
		})
	}
	if err := conn.CreateTopics(configs...); err != nil {
		t.Fatalf("chaos: create kafka topics: %v", err)
	}
}

func freePort() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = listener.Close() }()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	return port, err
}

func waitHTTP(t *testing.T, client *http.Client, endpoint string, timeout time.Duration, label string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(endpoint)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("chaos: %s not ready at %s within %s: %v", label, endpoint, timeout, lastErr)
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found from %s", dir)
		}
		dir = parent
	}
}

var keyCounter struct {
	sync.Mutex
	n int64
}

func newKey(prefix string) string {
	keyCounter.Lock()
	keyCounter.n++
	n := keyCounter.n
	keyCounter.Unlock()
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), n)
}
