package performance

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

func validReport() Report {
	return Report{
		Scenario:      "baseline",
		Date:          time.Date(2026, 12, 26, 22, 0, 0, 0, time.UTC),
		Hardware:      "Apple M1 Pro, 10 CPUs, 16 GB RAM",
		Version:       "go1.27.5 commit abc1234",
		Configuration: "VUs=5 duration=30s provider timeout=400ms",
		Metrics: Metrics{
			ThroughputRPS:          123.45,
			P50Ms:                  12.3,
			P95Ms:                  45.6,
			P99Ms:                  78.9,
			ErrorRate:              0.001,
			InternalP50Ms:          4.5,
			InternalP95Ms:          18.2,
			InternalP99Ms:          30.1,
			ExternalP50Ms:          8.0,
			ExternalP95Ms:          25.0,
			ExternalP99Ms:          40.0,
			AsyncAccepted:          10,
			AsyncCompleted:         10,
			AsyncCompletionRate:    1,
			AsyncCompletionP95Ms:   120,
			CPUSeconds:             1.5,
			MemoryMB:               42.5,
			GCCycles:               12,
			DBConnections:          4,
			OutboxPending:          0,
			OutboxOldestAgeSeconds: 0,
		},
		Invariants: harness.InvariantReport{
			PaymentsChecked:           10,
			LedgerEntriesChecked:      10,
			ExternalOperationsChecked: 20,
			Violations:                []string{},
		},
	}
}

func TestReportWriteMarkdownIncludesRequiredContextAndMetrics(t *testing.T) {
	report := validReport()
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"baseline",
		"2026-12-26T22:00:00Z",
		"Apple M1 Pro, 10 CPUs, 16 GB RAM",
		"go1.27.5 commit abc1234",
		"VUs=5 duration=30s provider timeout=400ms",
		"123.45 req/s",
		"p50=12.30 ms, p95=45.60 ms, p99=78.90 ms",
		"Latencia interna",
		"Latencia externa",
		"aceptadas=10, completadas=10, tasa=1.0000",
		"CPU:** 1.50 s",
		"Memoria:** 42.50 MB",
		"GC:** 12 ciclos",
		"Conexiones SQL:** 4",
		"pendientes=0, antiguedad maxima=0.00 s",
		"publicable: invariantes financieras cumplidas",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("report missing %q:\n%s", want, text)
		}
	}
	if !report.Successful() {
		t.Fatal("Successful() = false, want true")
	}
}

func TestReportWriteMarkdownLabelsLabObjectivesAsObjectives(t *testing.T) {
	report := validReport()
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "Objetivos de laboratorio (referencia, no resultados alcanzados)") {
		t.Fatalf("report does not label lab objectives:\n%s", text)
	}
	if !strings.Contains(text, "no afirma haberlos alcanzado") {
		t.Fatalf("report does not disclaim objective achievement:\n%s", text)
	}
	for _, objective := range LabObjectives {
		if !strings.Contains(text, objective) {
			t.Fatalf("report missing lab objective %q:\n%s", objective, text)
		}
	}
}

func TestReportWriteMarkdownNeverPublishesViolatedInvariantsAsSuccessful(t *testing.T) {
	report := validReport()
	report.Invariants.Violations = []string{"ledger entry lje_1 is unbalanced"}
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	if strings.Contains(text, "publicable: invariantes financieras cumplidas") {
		t.Fatalf("violated report claimed success:\n%s", text)
	}
	if !strings.Contains(text, "no publicable: invariantes financieras violadas") {
		t.Fatalf("violated report missing failure status:\n%s", text)
	}
	if !strings.Contains(text, "ledger entry lje_1 is unbalanced") {
		t.Fatalf("violated report missing violation detail:\n%s", text)
	}
	if report.Successful() {
		t.Fatal("Successful() = true with violated invariants")
	}
}

func TestReportWriteMarkdownRequiresHardwareVersionConfigurationAndDate(t *testing.T) {
	base := validReport()
	cases := map[string]func(*Report){
		"hardware":      func(r *Report) { r.Hardware = "" },
		"version":       func(r *Report) { r.Version = "" },
		"configuration": func(r *Report) { r.Configuration = "" },
		"date":          func(r *Report) { r.Date = time.Time{} },
		"scenario":      func(r *Report) { r.Scenario = "" },
	}
	for name, mutate := range cases {
		report := base
		mutate(&report)
		var out bytes.Buffer
		if err := report.WriteMarkdown(&out); err == nil {
			t.Fatalf("%s missing: WriteMarkdown() error = nil, want validation error", name)
		}
	}
}

func TestReportWriteMarkdownRendersStressDegradationPoint(t *testing.T) {
	report := validReport()
	report.Scenario = "stress"
	report.Metrics.DegradationPoint = "degradación observada desde ~30 VUs activos"
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"stress",
		"Punto de degradación:** degradación observada desde ~30 VUs activos",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("stress report missing %q:\n%s", want, text)
		}
	}
}

func TestReportWriteMarkdownRendersBeforeAfterComparison(t *testing.T) {
	report := validReport()
	before := report.Metrics
	before.ThroughputRPS = 100
	before.P95Ms = 60
	after := report.Metrics
	after.ThroughputRPS = 140
	after.P95Ms = 40
	report.Comparison = &Comparison{Optimization: "indice de pagos por tenant y created_at", Before: before, After: after}
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"Comparacion antes y despues",
		"indice de pagos por tenant y created_at",
		"Antes:** throughput=100.00 req/s, p95=60.00 ms",
		"Despues:** throughput=140.00 req/s, p95=40.00 ms",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("comparison missing %q:\n%s", want, text)
		}
	}
}
