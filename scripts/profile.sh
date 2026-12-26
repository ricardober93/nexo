#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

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
export NEXO_PROFILE_ADDR="0.0.0.0:6060"
export NEXO_PROFILE_PORT="${NEXO_PROFILE_PORT:-26060}"
export NEXO_RATE_LIMIT_REQUESTS="${NEXO_RATE_LIMIT_REQUESTS:-600000}"

API_URL="http://127.0.0.1:${NEXO_API_PORT}"
PROFILE_URL="http://127.0.0.1:${NEXO_PROFILE_PORT}"
PROM_URL="http://127.0.0.1:${NEXO_PROMETHEUS_PORT}"
PROFILE_VUS="${PROFILE_VUS:-4}"
PROFILE_DURATION="${PROFILE_DURATION:-30s}"
PROFILE_THINK_TIME="${PROFILE_THINK_TIME:-0.1}"
PROM_RANGE="${PROM_RANGE:-1m}"

for command in k6 go curl jq docker rsync; do
  if ! command -v "$command" >/dev/null 2>&1; then
    echo "profile.sh: $command not found in PATH" >&2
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
K6_PID=""
cleanup() {
  if [[ -n "$K6_PID" ]] && kill -0 "$K6_PID" 2>/dev/null; then
    kill "$K6_PID" 2>/dev/null || true
    wait "$K6_PID" 2>/dev/null || true
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

echo "profile: resetting compose project $COMPOSE_PROJECT_NAME with local pprof on 127.0.0.1:${NEXO_PROFILE_PORT}"
(cd "$BENCH_SRC" && "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true)
(cd "$BENCH_SRC" && "${COMPOSE[@]}" up -d --build postgres kafka provider-alpha provider-beta provider-gamma api worker prometheus >/dev/null)
for _ in $(seq 1 90); do
  if curl -fsS "${API_URL}/readyz" >/dev/null 2>&1 && curl -fsS "${PROFILE_URL}/debug/pprof/" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
curl -fsS "${API_URL}/readyz" >/dev/null
curl -fsS "${PROFILE_URL}/debug/pprof/" >/dev/null

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_DIR="$ROOT/docs/benchmarks/profiles/${STAMP}"
mkdir -p "$OUT_DIR"

echo "profile: starting k6 load (vus=$PROFILE_VUS duration=$PROFILE_DURATION)"
k6 run \
  --summary-export "$TMP_DIR/k6-summary.json" \
  -e API_URL="$API_URL" \
  -e VUS="$PROFILE_VUS" \
  -e DURATION="$PROFILE_DURATION" \
  -e THINK_TIME="$PROFILE_THINK_TIME" \
  "$ROOT/tests/performance/k6/scenarios/baseline.js" > "$OUT_DIR/k6.log" 2>&1 &
K6_PID=$!
sleep 2

echo "profile: capturing CPU profile (10s)"
curl -fsS "${PROFILE_URL}/debug/pprof/profile?seconds=10" -o "$OUT_DIR/cpu.pprof"
echo "profile: capturing heap and goroutine profiles"
curl -fsS "${PROFILE_URL}/debug/pprof/heap" -o "$OUT_DIR/heap.pprof"
curl -fsS "${PROFILE_URL}/debug/pprof/goroutine" -o "$OUT_DIR/goroutine.pprof"

prom_query() {
  local query="$1"
  curl -fsS -G --data-urlencode "query=$query" "${PROM_URL}/api/v1/query" \
    | jq -r '.data.result[0].value[1] // "0"' 2>/dev/null || echo "0"
}

format2() {
  awk -v value="$1" 'BEGIN { printf "%.2f", value }'
}

CPU_SECONDS="$(format2 "$(prom_query "sum(increase(nexo_process_cpu_seconds_total[${PROM_RANGE}]))")")"
MEMORY_MB="$(format2 "$(prom_query "max(max_over_time(nexo_process_memory_bytes[${PROM_RANGE}])) / 1048576")")"
GC_CYCLES="$(format2 "$(prom_query "sum(increase(nexo_process_gc_cycles_total[${PROM_RANGE}]))")")"
DB_CONNECTIONS="$(format2 "$(prom_query "max(max_over_time(nexo_db_connections{state=\"acquired\"}[${PROM_RANGE}]))")")"
OUTBOX_PENDING="$(format2 "$(prom_query "max(max_over_time(nexo_outbox_pending_events[${PROM_RANGE}]))")")"
OUTBOX_OLDEST="$(format2 "$(prom_query "max(max_over_time(nexo_outbox_oldest_age_seconds[${PROM_RANGE}]))")")"

wait "$K6_PID" || true
K6_PID=""

echo "profile: extracting API binary for pprof symbolization"
API_CONTAINER="$(cd "$BENCH_SRC" && "${COMPOSE[@]}" ps -q api)"
docker cp "${API_CONTAINER}:/app/nexo-api" "$TMP_DIR/nexo-api" >/dev/null
for profile in cpu heap goroutine; do
  go tool pprof -top -nodecount=25 "$TMP_DIR/nexo-api" "$OUT_DIR/${profile}.pprof" > "$OUT_DIR/${profile}-top.txt" 2>&1 || true
done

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
GIT_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
GO_VERSION="$(go version 2>/dev/null | awk '{print $3}' || echo unknown)"
K6_VERSION="$(k6 version 2>/dev/null | awk '{print $2}' || echo unknown)"

cat > "$OUT_DIR/README.md" <<EOF
# Perfil local de rendimiento

- Fecha (UTC): $(date -u +%Y-%m-%dT%H:%M:%SZ)
- Hardware: ${CPU_MODEL}, ${CPU_COUNT} CPUs, ${MEM_GB} GB RAM, $(uname -sr)
- Version: ${GO_VERSION} commit=${GIT_COMMIT} k6=${K6_VERSION}
- Configuracion de carga: vus=${PROFILE_VUS} duration=${PROFILE_DURATION} think_time_s=${PROFILE_THINK_TIME} rate_limit_requests=${NEXO_RATE_LIMIT_REQUESTS} scenario=baseline
- Perfilado: \`NEXO_PROFILE_ADDR=${NEXO_PROFILE_ADDR}\` solo en el stack local \`${COMPOSE_PROJECT_NAME}\`

## Recursos observados durante la carga

- CPU: ${CPU_SECONDS} s
- Memoria: ${MEMORY_MB} MB
- GC: ${GC_CYCLES} ciclos
- Conexiones SQL adquiridas (max): ${DB_CONNECTIONS}
- Outbox pendientes (max): ${OUTBOX_PENDING}
- Outbox antiguedad maxima: ${OUTBOX_OLDEST} s

## Perfiles

- \`cpu.pprof\` y \`cpu-top.txt\` (perfil de CPU de 10s)
- \`heap.pprof\` y \`heap-top.txt\`
- \`goroutine.pprof\` y \`goroutine-top.txt\`
- \`k6.log\` y \`k6-summary.json\`
EOF
if [[ -f "$TMP_DIR/k6-summary.json" ]]; then
  jq 'if .setup_data.token then .setup_data.token = "<redacted>" else . end' \
    "$TMP_DIR/k6-summary.json" > "$OUT_DIR/k6-summary.json" \
    || cp "$TMP_DIR/k6-summary.json" "$OUT_DIR/k6-summary.json"
fi
echo "profile: profiles written to $OUT_DIR"
echo "profile: stack left running with pprof enabled locally; stop with: docker compose -p $COMPOSE_PROJECT_NAME down -v"
