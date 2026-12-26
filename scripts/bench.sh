#!/usr/bin/env bash
set -euo pipefail

SCENARIO="${1:-baseline}"
if [[ $# -gt 0 ]]; then
  shift
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

case "$SCENARIO" in
  baseline | sustained | stress) ;;
  *)
    echo "bench.sh: unknown scenario '$SCENARIO' (available: baseline, sustained, stress)" >&2
    exit 2
    ;;
esac

MINUTES="${MINUTES:-60}"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --minutes)
      if [[ $# -lt 2 ]]; then
        echo "bench.sh: --minutes requires a value" >&2
        exit 2
      fi
      MINUTES="$2"
      shift 2
      ;;
    --minutes=*)
      MINUTES="${1#*=}"
      shift
      ;;
    *)
      echo "bench.sh: unknown argument '$1'" >&2
      exit 2
      ;;
  esac
done

if ! [[ "$MINUTES" =~ ^[0-9]+$ ]] || [[ "$MINUTES" -lt 1 ]]; then
  echo "bench.sh: minutes must be a positive integer, got '$MINUTES'" >&2
  exit 2
fi

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-nexo-bench}"
export NEXO_API_PORT="${NEXO_API_PORT:-28080}"
export NEXO_POSTGRES_PORT="${NEXO_POSTGRES_PORT:-25432}"
export NEXO_KAFKA_PORT="${NEXO_KAFKA_PORT:-29092}"
export NEXO_PROVIDER_ALPHA_PORT="${NEXO_PROVIDER_ALPHA_PORT:-28081}"
export NEXO_PROVIDER_BETA_PORT="${NEXO_PROVIDER_BETA_PORT:-28082}"
export NEXO_PROVIDER_GAMMA_PORT="${NEXO_PROVIDER_GAMMA_PORT:-28083}"
export NEXO_PROMETHEUS_PORT="${NEXO_PROMETHEUS_PORT:-29090}"
export NEXO_GRAFANA_PORT="${NEXO_GRAFANA_PORT:-23000}"
export NEXO_LOKI_PORT="${NEXO_LOKI_PORT:-23100}"
export NEXO_TEMPO_PORT="${NEXO_TEMPO_PORT:-23200}"
export NEXO_OTLP_GRPC_PORT="${NEXO_OTLP_GRPC_PORT:-24317}"
export NEXO_OTLP_HTTP_PORT="${NEXO_OTLP_HTTP_PORT:-24318}"
export NEXO_PROFILE_PORT="${NEXO_PROFILE_PORT:-26060}"
export NEXO_RATE_LIMIT_REQUESTS="${NEXO_RATE_LIMIT_REQUESTS:-600000}"

case "$SCENARIO" in
  baseline)
    VUS="${VUS:-2}"
    DURATION="${DURATION:-15s}"
    THINK_TIME="${THINK_TIME:-0.5}"
    PROM_RANGE="${PROM_RANGE:-2m}"
    K6_SCRIPT="baseline.js"
    CONFIGURATION_EXTRA=""
    ;;
  sustained)
    VUS="${VUS:-1}"
    DURATION="${DURATION:-${MINUTES}m}"
    THINK_TIME="${THINK_TIME:-1}"
    PROM_RANGE="${PROM_RANGE:-$((MINUTES + 1))m}"
    K6_SCRIPT="sustained.js"
    CONFIGURATION_EXTRA=" minutes=${MINUTES}"
    ;;
  stress)
    VUS="ramp"
    DURATION="stages"
    THINK_TIME="${THINK_TIME:-0.05}"
    PROM_RANGE="${PROM_RANGE:-3m}"
    K6_SCRIPT="stress.js"
    CONFIGURATION_EXTRA=" stages=${STRESS_STAGES:-default}"
    ;;
esac

API_URL="http://127.0.0.1:${NEXO_API_PORT}"
PROM_URL="http://127.0.0.1:${NEXO_PROMETHEUS_PORT}"

COMPARE_BEFORE="${NEXO_BENCH_COMPARE_BEFORE:-}"
OPTIMIZATION="${NEXO_BENCH_OPTIMIZATION:-}"
if [[ -n "$COMPARE_BEFORE" ]]; then
  if [[ -z "$OPTIMIZATION" ]]; then
    echo "bench.sh: NEXO_BENCH_OPTIMIZATION is required with NEXO_BENCH_COMPARE_BEFORE" >&2
    exit 2
  fi
  if [[ ! -f "$COMPARE_BEFORE" ]]; then
    echo "bench.sh: NEXO_BENCH_COMPARE_BEFORE file not found: $COMPARE_BEFORE" >&2
    exit 2
  fi
fi

for command in k6 jq docker rsync curl; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "bench.sh: $command not found in PATH" >&2
    exit 1
  fi
done

BENCH_SRC="${NEXO_BENCH_SRC:-$HOME/.cache/nexo-bench-src}"
mkdir -p "$BENCH_SRC"
rsync -a --delete \
  --exclude '.git' \
  --exclude 'web' \
  --exclude 'docs' \
  --exclude 'openspec' \
  --exclude 'sdk' \
  --exclude 'bin' \
  --exclude 'dist' \
  --exclude '._*' \
  "$ROOT/" "$BENCH_SRC/"
sed -i.bak 's/scrape_interval: 15s/scrape_interval: 2s/; s/evaluation_interval: 15s/evaluation_interval: 2s/' \
  "$BENCH_SRC/deploy/observability/prometheus/prometheus.yml"
rm -f "$BENCH_SRC/deploy/observability/prometheus/prometheus.yml.bak"

COMPOSE=(docker compose -p "$COMPOSE_PROJECT_NAME")
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "bench: resetting compose project $COMPOSE_PROJECT_NAME"
(cd "$BENCH_SRC" && "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true)
echo "bench: starting compose stack"
(cd "$BENCH_SRC" && "${COMPOSE[@]}" up -d --build postgres kafka provider-alpha provider-beta provider-gamma api worker prometheus >/dev/null)

echo "bench: waiting for API and Prometheus"
for _ in $(seq 1 90); do
  if curl -fsS "${API_URL}/readyz" >/dev/null 2>&1 && curl -fsS "${PROM_URL}/-/ready" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
curl -fsS "${API_URL}/readyz" >/dev/null
curl -fsS "${PROM_URL}/-/ready" >/dev/null
sleep 2

SUMMARY="$TMP_DIR/k6-summary.json"
K6_ENV=(-e API_URL="$API_URL" -e THINK_TIME="$THINK_TIME")
if [[ "$SCENARIO" == "baseline" ]]; then
  K6_ENV+=(-e VUS="$VUS" -e DURATION="$DURATION")
elif [[ "$SCENARIO" == "sustained" ]]; then
  K6_ENV+=(-e VUS="$VUS" -e MINUTES="$MINUTES")
else
  if [[ -n "${STRESS_STAGES:-}" ]]; then
    K6_ENV+=(-e STRESS_STAGES="$STRESS_STAGES")
  fi
fi

echo "bench: running k6 $SCENARIO (vus=$VUS duration=$DURATION think_time=${THINK_TIME}s)"
set +e
k6 run \
  --summary-export "$SUMMARY" \
  --summary-trend-stats "avg,min,med,max,p(50),p(90),p(95),p(99)" \
  "${K6_ENV[@]}" \
  "$ROOT/tests/performance/k6/scenarios/${K6_SCRIPT}"
K6_EXIT=$?
set -e
sleep 3

echo "bench: verifying financial invariants"
INVARIANTS="$TMP_DIR/invariants.json"
PROVIDERS="alpha-pay=http://127.0.0.1:${NEXO_PROVIDER_ALPHA_PORT},beta-pay=http://127.0.0.1:${NEXO_PROVIDER_BETA_PORT},gamma-pay=http://127.0.0.1:${NEXO_PROVIDER_GAMMA_PORT}"
go run ./tests/performance/cmd/benchverify \
  -api-url "$API_URL" \
  -providers "$PROVIDERS" \
  -timeout "${VERIFY_TIMEOUT:-10m}" \
  -output "$INVARIANTS"

prom_query() {
  local query="$1"
  curl -fsS -G --data-urlencode "query=$query" "${PROM_URL}/api/v1/query" \
    | jq -r '.data.result[0].value[1] // "0"' 2>/dev/null || echo "0"
}

ms_from_seconds() {
  awk -v value="$1" 'BEGIN { printf "%.2f", value * 1000 }'
}

INTERNAL_P50="$(ms_from_seconds "$(prom_query "histogram_quantile(0.50, sum by (le) (rate(nexo_internal_operation_duration_seconds_bucket[${PROM_RANGE}])))")")"
INTERNAL_P95="$(ms_from_seconds "$(prom_query "histogram_quantile(0.95, sum by (le) (rate(nexo_internal_operation_duration_seconds_bucket[${PROM_RANGE}])))")")"
INTERNAL_P99="$(ms_from_seconds "$(prom_query "histogram_quantile(0.99, sum by (le) (rate(nexo_internal_operation_duration_seconds_bucket[${PROM_RANGE}])))")")"
EXTERNAL_P50="$(ms_from_seconds "$(prom_query "histogram_quantile(0.50, sum by (le) (rate(nexo_provider_request_duration_seconds_bucket[${PROM_RANGE}])))")")"
EXTERNAL_P95="$(ms_from_seconds "$(prom_query "histogram_quantile(0.95, sum by (le) (rate(nexo_provider_request_duration_seconds_bucket[${PROM_RANGE}])))")")"
EXTERNAL_P99="$(ms_from_seconds "$(prom_query "histogram_quantile(0.99, sum by (le) (rate(nexo_provider_request_duration_seconds_bucket[${PROM_RANGE}])))")")"
CPU_SECONDS="$(prom_query "sum(increase(nexo_process_cpu_seconds_total[${PROM_RANGE}]))")"
MEMORY_MB="$(prom_query "max(max_over_time(nexo_process_memory_bytes[${PROM_RANGE}])) / 1048576")"
GC_CYCLES="$(prom_query "sum(increase(nexo_process_gc_cycles_total[${PROM_RANGE}]))")"
DB_CONNECTIONS="$(prom_query "max(max_over_time(nexo_db_connections{state=\"acquired\"}[${PROM_RANGE}]))")"
OUTBOX_PENDING="$(prom_query "max(max_over_time(nexo_outbox_pending_events[${PROM_RANGE}]))")"
OUTBOX_OLDEST="$(prom_query "max(max_over_time(nexo_outbox_oldest_age_seconds[${PROM_RANGE}]))")"

THROUGHPUT="$(jq -r '.metrics.http_reqs.rate // .metrics.http_reqs.values.rate // 0' "$SUMMARY")"
P50="$(jq -r '.metrics.http_req_duration["p(50)"] // .metrics.http_req_duration.med // .metrics.http_req_duration.values["p(50)"] // .metrics.http_req_duration.values.med // 0' "$SUMMARY")"
P95="$(jq -r '.metrics.http_req_duration["p(95)"] // .metrics.http_req_duration.values["p(95)"] // 0' "$SUMMARY")"
P99="$(jq -r '.metrics.http_req_duration["p(99)"] // .metrics.http_req_duration.values["p(99)"] // 0' "$SUMMARY")"
ERROR_RATE="$(jq -r '.metrics.http_req_failed.value // .metrics.http_req_failed.values.rate // 0' "$SUMMARY")"
ASYNC_ACCEPTED="$(jq -r '.metrics.async_accepted.count // .metrics.async_accepted.values.count // 0' "$SUMMARY")"
ASYNC_COMPLETED="$(jq -r '.metrics.async_completed.count // .metrics.async_completed.values.count // 0' "$SUMMARY")"
ASYNC_P95="$(jq -r '.metrics.async_completion_time["p(95)"] // .metrics.async_completion_time.values["p(95)"] // 0' "$SUMMARY")"
ASYNC_RATE="$(awk -v accepted="$ASYNC_ACCEPTED" -v completed="$ASYNC_COMPLETED" 'BEGIN { if (accepted > 0) printf "%.4f", completed / accepted; else printf "0" }')"

DEGRADATION_POINT=""
if [[ "$SCENARIO" == "stress" ]]; then
  DEGRADATION_VUS="$(jq -r '.metrics.degradation_vus.min // .metrics.degradation_vus.values.min // "null"' "$SUMMARY")"
  if [[ "$DEGRADATION_VUS" == "null" || -z "$DEGRADATION_VUS" ]]; then
    DEGRADATION_POINT="sin degradación observada (ninguna respuesta 5xx/429 ni latencia > 2000 ms)"
  else
    DEGRADATION_POINT="$(awk -v vus="$DEGRADATION_VUS" 'BEGIN { printf "degradación observada desde ~%.0f VUs activos (respuesta 5xx/429 o latencia > 2000 ms)", vus }')"
  fi
fi

if [[ "$(uname -s)" == "Darwin" ]]; then
  CPU_MODEL="$(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m)"
  CPU_COUNT="$(sysctl -n hw.ncpu 2>/dev/null || echo unknown)"
  MEM_BYTES="$(sysctl -n hw.memsize 2>/dev/null || echo 0)"
else
  CPU_MODEL="$(lscpu 2>/dev/null | awk -F: '/Model name/ {gsub(/^ +/, "", $2); print $2; exit}' || uname -m)"
  CPU_COUNT="$(nproc 2>/dev/null || echo unknown)"
  MEM_BYTES="$(awk '/MemTotal/ {print $2 * 1024}' /proc/meminfo 2>/dev/null || echo 0)"
fi
MEM_GB="$(awk -v bytes="$MEM_BYTES" 'BEGIN { printf "%.1f", bytes / 1073741824 }')"
OS_NAME="$(uname -sr)"
HARDWARE="${CPU_MODEL}, ${CPU_COUNT} CPUs, ${MEM_GB} GB RAM, ${OS_NAME}"

GIT_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
GO_VERSION="$(go version 2>/dev/null | awk '{print $3}' || echo unknown)"
K6_VERSION="$(k6 version 2>/dev/null | awk '{print $2}' || echo unknown)"
VERSION="${GO_VERSION} commit=${GIT_COMMIT} k6=${K6_VERSION}"
CONFIGURATION="vus=${VUS} duration=${DURATION}${CONFIGURATION_EXTRA} think_time_s=${THINK_TIME} provider_timeout_ms=5000 rate_limit_requests=${NEXO_RATE_LIMIT_REQUESTS} compose_project=${COMPOSE_PROJECT_NAME} scenario=${SCENARIO}"

mkdir -p "$ROOT/docs/benchmarks/reports"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
REPORT_FILE="$ROOT/docs/benchmarks/reports/${SCENARIO}-${STAMP}.md"
REPORT_JSON="$ROOT/docs/benchmarks/reports/${SCENARIO}-${STAMP}.json"
INPUT_JSON="$TMP_DIR/report-input.json"

METRICS_JSON="$(jq -n \
  --argjson throughput "$THROUGHPUT" \
  --argjson p50 "$P50" \
  --argjson p95 "$P95" \
  --argjson p99 "$P99" \
  --argjson error_rate "$ERROR_RATE" \
  --argjson internal_p50 "$INTERNAL_P50" \
  --argjson internal_p95 "$INTERNAL_P95" \
  --argjson internal_p99 "$INTERNAL_P99" \
  --argjson external_p50 "$EXTERNAL_P50" \
  --argjson external_p95 "$EXTERNAL_P95" \
  --argjson external_p99 "$EXTERNAL_P99" \
  --argjson async_accepted "$ASYNC_ACCEPTED" \
  --argjson async_completed "$ASYNC_COMPLETED" \
  --argjson async_completion_rate "$ASYNC_RATE" \
  --argjson async_completion_p95 "$ASYNC_P95" \
  --argjson cpu_seconds "$CPU_SECONDS" \
  --argjson memory_mb "$MEMORY_MB" \
  --argjson gc_cycles "$GC_CYCLES" \
  --argjson db_connections "$DB_CONNECTIONS" \
  --argjson outbox_pending "$OUTBOX_PENDING" \
  --argjson outbox_oldest "$OUTBOX_OLDEST" \
  --arg degradation_point "$DEGRADATION_POINT" \
  '{
    throughput_rps: $throughput,
    p50_ms: $p50,
    p95_ms: $p95,
    p99_ms: $p99,
    error_rate: $error_rate,
    internal_p50_ms: $internal_p50,
    internal_p95_ms: $internal_p95,
    internal_p99_ms: $internal_p99,
    external_p50_ms: $external_p50,
    external_p95_ms: $external_p95,
    external_p99_ms: $external_p99,
    async_accepted: $async_accepted,
    async_completed: $async_completed,
    async_completion_rate: $async_completion_rate,
    async_completion_p95_ms: $async_completion_p95,
    cpu_seconds: $cpu_seconds,
    memory_mb: $memory_mb,
    gc_cycles: $gc_cycles,
    db_connections: $db_connections,
    outbox_pending: $outbox_pending,
    outbox_oldest_age_seconds: $outbox_oldest,
    degradation_point: (if $degradation_point == "" then null else $degradation_point end)
  }')"

COMPARISON_JSON="null"
if [[ -n "$COMPARE_BEFORE" ]]; then
  COMPARISON_JSON="$(jq -n \
    --arg optimization "$OPTIMIZATION" \
    --slurpfile before "$COMPARE_BEFORE" \
    --argjson after "$METRICS_JSON" \
    '{optimization: $optimization, before: $before[0].metrics, after: $after}')"
fi

jq -n \
  --arg scenario "$SCENARIO" \
  --arg date "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --arg hardware "$HARDWARE" \
  --arg version "$VERSION" \
  --arg configuration "$CONFIGURATION" \
  --argjson metrics "$METRICS_JSON" \
  --argjson comparison "$COMPARISON_JSON" \
  --slurpfile invariants "$INVARIANTS" \
  '{
    scenario: $scenario,
    date: $date,
    hardware: $hardware,
    version: $version,
    configuration: $configuration,
    metrics: $metrics,
    invariants: $invariants[0],
    comparison: $comparison
  }' > "$INPUT_JSON"

cp "$INPUT_JSON" "$REPORT_JSON"
go run ./tests/performance/cmd/benchreport -input "$INPUT_JSON" -output "$REPORT_FILE"
echo "bench: report written to $REPORT_FILE"
echo "bench: report input written to $REPORT_JSON"

INVARIANTS_OK=0
if ! jq -e '.violations | length == 0' "$INVARIANTS" >/dev/null; then
  INVARIANTS_OK=1
  echo "bench: financial invariants violated" >&2
  jq -r '.violations[]' "$INVARIANTS" >&2
fi
if [[ $K6_EXIT -ne 0 ]]; then
  echo "bench: k6 exited with status $K6_EXIT" >&2
fi
echo "bench: stack left running; stop with: docker compose -p $COMPOSE_PROJECT_NAME down -v"
if [[ $K6_EXIT -ne 0 || $INVARIANTS_OK -ne 0 ]]; then
  exit 1
fi
