package chaos

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ricardober93/nexo/tests/chaos/harness"
)

func TestReportWriteMarkdownIncludesEnvironmentDateAndTimes(t *testing.T) {
	report := Report{
		Experiment:    "TestTimeoutAfterAuthorizeEffect",
		InjectedFault: "respuesta de AUTHORIZE retrasada 1500ms",
		Invariants: harness.InvariantReport{
			PaymentsChecked:           1,
			LedgerEntriesChecked:      0,
			ExternalOperationsChecked: 1,
			Violations:                []string{},
		},
		DetectionTime: 450 * time.Millisecond,
		RecoveryTime:  120 * time.Millisecond,
		Environment:   "os=darwin arch=arm64 go=go1.27.5 docker=29.5.2",
		Date:          time.Date(2026, 12, 26, 20, 55, 0, 0, time.UTC),
		Reproduced:    true,
	}
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"TestTimeoutAfterAuthorizeEffect",
		"respuesta de AUTHORIZE retrasada 1500ms",
		"os=darwin arch=arm64 go=go1.27.5 docker=29.5.2",
		"2026-12-26T20:55:00Z",
		"Fallo reproducido:** si",
		"450ms",
		"120ms",
		"Invariantes:** cumplidas",
		"Resultado:** exitoso",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("report missing %q:\n%s", want, text)
		}
	}
	if !report.Successful() {
		t.Fatal("Successful() = false, want true")
	}
}

func TestReportWriteMarkdownMarksNonReproducedWithoutClaimingResults(t *testing.T) {
	report := Report{
		Experiment:    "TestKafkaDownNoEventLoss",
		InjectedFault: "kafka detenido",
		Invariants:    harness.InvariantReport{Violations: []string{}},
		DetectionTime: time.Second,
		RecoveryTime:  time.Second,
		Environment:   "os=linux arch=amd64",
		Date:          time.Date(2026, 12, 26, 21, 0, 0, 0, time.UTC),
		Reproduced:    false,
	}
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "Fallo reproducido:** no") {
		t.Fatalf("report missing non-reproduced marker:\n%s", text)
	}
	if strings.Contains(text, "Resultado:** exitoso") {
		t.Fatalf("non-reproduced report claimed success:\n%s", text)
	}
	if !strings.Contains(text, "no aplica (fallo no reproducido)") {
		t.Fatalf("non-reproduced report did not mark times as not applicable:\n%s", text)
	}
	if report.Successful() {
		t.Fatal("Successful() = true for non-reproduced report")
	}
}

func TestReportWriteMarkdownShowsInvariantViolationsAndNeverClaimsSuccess(t *testing.T) {
	report := Report{
		Experiment:    "TestTimeoutAfterCaptureEffect",
		InjectedFault: "respuesta de CAPTURE retrasada",
		Invariants: harness.InvariantReport{
			PaymentsChecked: 1,
			Violations:      []string{"payment pay_1 has 2 successful external captures"},
		},
		DetectionTime: 400 * time.Millisecond,
		RecoveryTime:  50 * time.Millisecond,
		Environment:   "os=darwin arch=arm64",
		Date:          time.Date(2026, 12, 26, 21, 5, 0, 0, time.UTC),
		Reproduced:    true,
	}
	var out bytes.Buffer
	if err := report.WriteMarkdown(&out); err != nil {
		t.Fatalf("WriteMarkdown() unexpected error = %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "payment pay_1 has 2 successful external captures") {
		t.Fatalf("report missing violation:\n%s", text)
	}
	if strings.Contains(text, "Resultado:** exitoso") {
		t.Fatalf("report with violations claimed success:\n%s", text)
	}
	if !strings.Contains(text, "invariantes financieras violadas") {
		t.Fatalf("report did not mark violated invariants:\n%s", text)
	}
	if report.Successful() {
		t.Fatal("Successful() = true with violated invariants")
	}
}

func TestReportWriteMarkdownRequiresExperimentEnvironmentAndDate(t *testing.T) {
	valid := Report{
		Experiment:  "TestX",
		Environment: "local",
		Date:        time.Now().UTC(),
		Reproduced:  true,
	}
	cases := []Report{
		{Experiment: "", Environment: valid.Environment, Date: valid.Date},
		{Experiment: valid.Experiment, Environment: "", Date: valid.Date},
		{Experiment: valid.Experiment, Environment: valid.Environment, Date: time.Time{}},
	}
	for i, report := range cases {
		var out bytes.Buffer
		if err := report.WriteMarkdown(&out); err == nil {
			t.Fatalf("case %d: WriteMarkdown() error = nil, want validation error", i)
		}
	}
}
