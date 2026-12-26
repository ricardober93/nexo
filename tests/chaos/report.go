package chaos

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

// Report describes one chaos experiment execution honestly: it records the
// injected fault, verified invariants, measured times and environment.
type Report struct {
	Experiment    string
	InjectedFault string
	Invariants    harness.InvariantReport
	DetectionTime time.Duration
	RecoveryTime  time.Duration
	Environment   string
	Date          time.Time
	Reproduced    bool
}

// Successful reports whether the experiment reproduced the fault and kept all
// financial invariants.
func (r Report) Successful() bool {
	return r.Reproduced && r.Invariants.OK()
}

// WriteMarkdown renders the report in Markdown. A non-reproduced experiment is
// documented as such and never presented as a successful result.
func (r Report) WriteMarkdown(w io.Writer) error {
	if strings.TrimSpace(r.Experiment) == "" {
		return errors.New("chaos report: experiment is required")
	}
	if strings.TrimSpace(r.Environment) == "" {
		return errors.New("chaos report: environment is required")
	}
	if r.Date.IsZero() {
		return errors.New("chaos report: date is required")
	}
	reproduced := "si"
	if !r.Reproduced {
		reproduced = "no"
	}
	invariantsStatus := "cumplidas"
	if !r.Invariants.OK() {
		invariantsStatus = "violadas"
	}
	result := "exitoso"
	if !r.Reproduced {
		result = "no exitoso: fallo no reproducido"
	} else if !r.Invariants.OK() {
		result = "no exitoso: invariantes financieras violadas"
	}
	detection := r.DetectionTime.Round(time.Millisecond).String()
	recovery := r.RecoveryTime.Round(time.Millisecond).String()
	if !r.Reproduced {
		detection = "no aplica (fallo no reproducido)"
		recovery = "no aplica (fallo no reproducido)"
	}

	var b strings.Builder
	b.WriteString("# Reporte de experimento de caos\n\n")
	fmt.Fprintf(&b, "- **Experimento:** %s\n", r.Experiment)
	fmt.Fprintf(&b, "- **Fallo inyectado:** %s\n", r.InjectedFault)
	fmt.Fprintf(&b, "- **Entorno:** %s\n", r.Environment)
	fmt.Fprintf(&b, "- **Fecha (UTC):** %s\n", r.Date.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Fallo reproducido:** %s\n", reproduced)
	fmt.Fprintf(&b, "- **Tiempo de deteccion:** %s\n", detection)
	fmt.Fprintf(&b, "- **Tiempo de recuperacion:** %s\n", recovery)
	fmt.Fprintf(&b, "- **Invariantes:** %s (pagos=%d, asientos=%d, operaciones externas=%d)\n",
		invariantsStatus, r.Invariants.PaymentsChecked, r.Invariants.LedgerEntriesChecked, r.Invariants.ExternalOperationsChecked)
	fmt.Fprintf(&b, "- **Resultado:** %s\n", result)
	if !r.Invariants.OK() {
		b.WriteString("\n## Invariantes violadas\n\n")
		for _, violation := range r.Invariants.Violations {
			fmt.Fprintf(&b, "- %s\n", violation)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
