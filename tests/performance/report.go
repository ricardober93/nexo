package performance

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

// LabObjectives lists the laboratory targets. They are reference objectives
// and are never presented as measured results.
var LabObjectives = []string{
	"500 solicitudes por segundo",
	"p95 interno menor a 200 ms",
	"carga sostenida de 60 minutos",
	"90% de cobertura de dominio",
}

// Metrics contains the measured values of one load-test scenario.
type Metrics struct {
	ThroughputRPS          float64 `json:"throughput_rps"`
	P50Ms                  float64 `json:"p50_ms"`
	P95Ms                  float64 `json:"p95_ms"`
	P99Ms                  float64 `json:"p99_ms"`
	ErrorRate              float64 `json:"error_rate"`
	InternalP50Ms          float64 `json:"internal_p50_ms"`
	InternalP95Ms          float64 `json:"internal_p95_ms"`
	InternalP99Ms          float64 `json:"internal_p99_ms"`
	ExternalP50Ms          float64 `json:"external_p50_ms"`
	ExternalP95Ms          float64 `json:"external_p95_ms"`
	ExternalP99Ms          float64 `json:"external_p99_ms"`
	AsyncAccepted          float64 `json:"async_accepted"`
	AsyncCompleted         float64 `json:"async_completed"`
	AsyncCompletionRate    float64 `json:"async_completion_rate"`
	AsyncCompletionP95Ms   float64 `json:"async_completion_p95_ms"`
	CPUSeconds             float64 `json:"cpu_seconds"`
	MemoryMB               float64 `json:"memory_mb"`
	GCCycles               float64 `json:"gc_cycles"`
	DBConnections          float64 `json:"db_connections"`
	OutboxPending          float64 `json:"outbox_pending"`
	OutboxOldestAgeSeconds float64 `json:"outbox_oldest_age_seconds"`
	DegradationPoint       string  `json:"degradation_point,omitempty"`
}

// Comparison records a measured before/after optimization comparison.
type Comparison struct {
	Optimization string  `json:"optimization"`
	Before       Metrics `json:"before"`
	After        Metrics `json:"after"`
}

// Report describes one performance execution with all the context required to
// judge whether its numbers are reproducible.
type Report struct {
	Scenario      string                  `json:"scenario"`
	Date          time.Time               `json:"date"`
	Hardware      string                  `json:"hardware"`
	Version       string                  `json:"version"`
	Configuration string                  `json:"configuration"`
	Metrics       Metrics                 `json:"metrics"`
	Invariants    harness.InvariantReport `json:"invariants"`
	Comparison    *Comparison             `json:"comparison,omitempty"`
}

// Successful reports whether the run can be published as successful. A run
// with violated financial invariants is never successful.
func (r Report) Successful() bool {
	return r.Invariants.OK()
}

// WriteMarkdown renders the report. It requires hardware, version,
// configuration and date so no result is published without context.
func (r Report) WriteMarkdown(w io.Writer) error {
	if strings.TrimSpace(r.Scenario) == "" {
		return errors.New("performance report: scenario is required")
	}
	if strings.TrimSpace(r.Hardware) == "" {
		return errors.New("performance report: hardware is required")
	}
	if strings.TrimSpace(r.Version) == "" {
		return errors.New("performance report: version is required")
	}
	if strings.TrimSpace(r.Configuration) == "" {
		return errors.New("performance report: configuration is required")
	}
	if r.Date.IsZero() {
		return errors.New("performance report: date is required")
	}
	result := "publicable: invariantes financieras cumplidas"
	if !r.Invariants.OK() {
		result = "no publicable: invariantes financieras violadas"
	}

	var b strings.Builder
	b.WriteString("# Reporte de rendimiento\n\n")
	fmt.Fprintf(&b, "- **Escenario:** %s\n", r.Scenario)
	fmt.Fprintf(&b, "- **Fecha (UTC):** %s\n", r.Date.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Hardware:** %s\n", r.Hardware)
	fmt.Fprintf(&b, "- **Version:** %s\n", r.Version)
	fmt.Fprintf(&b, "- **Configuración:** %s\n", r.Configuration)
	fmt.Fprintf(&b, "- **Resultado:** %s\n", result)

	m := r.Metrics
	b.WriteString("\n## Métricas medidas\n\n")
	fmt.Fprintf(&b, "- **Throughput:** %.2f req/s\n", m.ThroughputRPS)
	fmt.Fprintf(&b, "- **Latencia extremo a extremo:** p50=%.2f ms, p95=%.2f ms, p99=%.2f ms\n", m.P50Ms, m.P95Ms, m.P99Ms)
	fmt.Fprintf(&b, "- **Tasa de errores:** %.4f\n", m.ErrorRate)
	fmt.Fprintf(&b, "- **Latencia interna (API sin espera de proveedor):** p50=%.2f ms, p95=%.2f ms, p99=%.2f ms\n",
		m.InternalP50Ms, m.InternalP95Ms, m.InternalP99Ms)
	fmt.Fprintf(&b, "- **Latencia externa (proveedores simulados):** p50=%.2f ms, p95=%.2f ms, p99=%.2f ms\n",
		m.ExternalP50Ms, m.ExternalP95Ms, m.ExternalP99Ms)
	fmt.Fprintf(&b, "- **Operaciones asincronas:** aceptadas=%.0f, completadas=%.0f, tasa=%.4f, p95 hasta estado final=%.2f ms\n",
		m.AsyncAccepted, m.AsyncCompleted, m.AsyncCompletionRate, m.AsyncCompletionP95Ms)
	fmt.Fprintf(&b, "- **CPU:** %.2f s\n", m.CPUSeconds)
	fmt.Fprintf(&b, "- **Memoria:** %.2f MB\n", m.MemoryMB)
	fmt.Fprintf(&b, "- **GC:** %.0f ciclos\n", m.GCCycles)
	fmt.Fprintf(&b, "- **Conexiones SQL:** %.0f\n", m.DBConnections)
	fmt.Fprintf(&b, "- **Outbox:** pendientes=%.0f, antiguedad maxima=%.2f s\n", m.OutboxPending, m.OutboxOldestAgeSeconds)
	if strings.TrimSpace(m.DegradationPoint) != "" {
		fmt.Fprintf(&b, "- **Punto de degradación:** %s\n", m.DegradationPoint)
	}

	b.WriteString("\n## Objetivos de laboratorio (referencia, no resultados alcanzados)\n\n")
	b.WriteString("Los siguientes valores son objetivos de laboratorio; este reporte no afirma haberlos alcanzado.\n\n")
	for _, objective := range LabObjectives {
		fmt.Fprintf(&b, "- %s\n", objective)
	}

	b.WriteString("\n## Invariantes financieras\n\n")
	status := "cumplidas"
	if !r.Invariants.OK() {
		status = "violadas"
	}
	fmt.Fprintf(&b, "- **Estado:** %s (pagos=%d, asientos=%d, operaciones externas=%d)\n",
		status, r.Invariants.PaymentsChecked, r.Invariants.LedgerEntriesChecked, r.Invariants.ExternalOperationsChecked)
	if !r.Invariants.OK() {
		b.WriteString("\n### Invariantes violadas\n\n")
		for _, violation := range r.Invariants.Violations {
			fmt.Fprintf(&b, "- %s\n", violation)
		}
	}

	if r.Comparison != nil {
		b.WriteString("\n## Comparacion antes y despues\n\n")
		fmt.Fprintf(&b, "- **Optimización:** %s\n", r.Comparison.Optimization)
		fmt.Fprintf(&b, "- **Antes:** throughput=%.2f req/s, p95=%.2f ms, p99=%.2f ms, errores=%.4f\n",
			r.Comparison.Before.ThroughputRPS, r.Comparison.Before.P95Ms, r.Comparison.Before.P99Ms, r.Comparison.Before.ErrorRate)
		fmt.Fprintf(&b, "- **Despues:** throughput=%.2f req/s, p95=%.2f ms, p99=%.2f ms, errores=%.4f\n",
			r.Comparison.After.ThroughputRPS, r.Comparison.After.P95Ms, r.Comparison.After.P99Ms, r.Comparison.After.ErrorRate)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
