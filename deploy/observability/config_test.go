package observability_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type alertRuleFile struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestComposeIncludesObservabilityStack(t *testing.T) {
	root := repoRoot(t)
	var compose struct {
		Include  []string `yaml:"include"`
		Services map[string]struct {
			Image       string         `yaml:"image"`
			Volumes     []string       `yaml:"volumes"`
			Ports       []string       `yaml:"ports"`
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
		Volumes map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "compose.yaml"))), &compose); err != nil {
		t.Fatalf("parse root compose.yaml: %v", err)
	}
	foundInclude := false
	for _, inc := range compose.Include {
		if inc == "deploy/observability/compose.yaml" {
			foundInclude = true
		}
	}
	if !foundInclude {
		t.Fatalf("root compose.yaml does not include deploy/observability/compose.yaml: %v", compose.Include)
	}
	for _, service := range []string{"api", "worker"} {
		svc, ok := compose.Services[service]
		if !ok {
			t.Fatalf("root compose.yaml missing service %q", service)
		}
		if got := toString(svc.Environment["OTLP_ENDPOINT"]); got != "http://otel-collector:4318" {
			t.Errorf("%s OTLP_ENDPOINT = %q", service, got)
		}
		if got := toString(svc.Environment["NEXO_LOG_FILE"]); !strings.HasPrefix(got, "/var/log/nexo/") {
			t.Errorf("%s NEXO_LOG_FILE = %q", service, got)
		}
		if !containsPrefix(svc.Volumes, "nexo-logs:/var/log/nexo") {
			t.Errorf("%s does not mount shared log volume: %v", service, svc.Volumes)
		}
	}
	if got := toString(compose.Services["worker"].Environment["NEXO_WORKER_METRICS_ADDR"]); got != ":9090" {
		t.Errorf("worker NEXO_WORKER_METRICS_ADDR = %q, want :9090", got)
	}
	for _, volume := range []string{"nexo-logs", "nexo-prometheus-data", "nexo-grafana-data", "nexo-loki-data", "nexo-tempo-data"} {
		if _, ok := compose.Volumes[volume]; !ok {
			t.Errorf("root compose.yaml missing volume %q", volume)
		}
	}

	var stack struct {
		Services map[string]struct {
			Image   string   `yaml:"image"`
			Volumes []string `yaml:"volumes"`
			Command any      `yaml:"command"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "deploy/observability/compose.yaml"))), &stack); err != nil {
		t.Fatalf("parse observability compose: %v", err)
	}
	for _, service := range []string{"otel-collector", "prometheus", "grafana", "loki", "tempo"} {
		svc, ok := stack.Services[service]
		if !ok {
			t.Fatalf("observability compose missing service %q", service)
		}
		if svc.Image == "" {
			t.Errorf("service %q has no image", service)
		}
	}
	grafana := stack.Services["grafana"]
	if !containsPrefix(grafana.Volumes, "./grafana/provisioning:/etc/grafana/provisioning:ro") {
		t.Errorf("grafana does not provision config: %v", grafana.Volumes)
	}
	if !containsPrefix(grafana.Volumes, "./grafana/dashboards:/var/lib/grafana/dashboards:ro") {
		t.Errorf("grafana does not provision dashboards: %v", grafana.Volumes)
	}
}

func TestCollectorPrometheusAndGrafanaProvisioning(t *testing.T) {
	root := repoRoot(t)
	obs := filepath.Join(root, "deploy/observability")

	var collector struct {
		Receivers map[string]any `yaml:"receivers"`
		Exporters map[string]any `yaml:"exporters"`
		Service   struct {
			Pipelines map[string]struct {
				Receivers []string `yaml:"receivers"`
				Exporters []string `yaml:"exporters"`
			} `yaml:"pipelines"`
		} `yaml:"service"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(obs, "otel-collector.yaml"))), &collector); err != nil {
		t.Fatalf("parse otel-collector.yaml: %v", err)
	}
	if _, ok := collector.Receivers["otlp"]; !ok {
		t.Error("collector missing otlp receiver")
	}
	if _, ok := collector.Receivers["filelog"]; !ok {
		t.Error("collector missing filelog receiver for logs")
	}
	for _, exporter := range []string{"otlp/tempo", "loki"} {
		if _, ok := collector.Exporters[exporter]; !ok {
			t.Errorf("collector missing exporter %q", exporter)
		}
	}
	for _, pipeline := range []string{"traces", "metrics", "logs"} {
		if len(collector.Service.Pipelines[pipeline].Receivers) == 0 || len(collector.Service.Pipelines[pipeline].Exporters) == 0 {
			t.Errorf("collector pipeline %q is not configured: %+v", pipeline, collector.Service.Pipelines[pipeline])
		}
	}

	var prometheus struct {
		RuleFiles     []string `yaml:"rule_files"`
		ScrapeConfigs []struct {
			JobName       string `yaml:"job_name"`
			MetricsPath   string `yaml:"metrics_path"`
			StaticConfigs []struct {
				Targets []string `yaml:"targets"`
			} `yaml:"static_configs"`
		} `yaml:"scrape_configs"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(obs, "prometheus/prometheus.yml"))), &prometheus); err != nil {
		t.Fatalf("parse prometheus.yml: %v", err)
	}
	if len(prometheus.RuleFiles) == 0 || !strings.Contains(prometheus.RuleFiles[0], "nexo.rules.yml") {
		t.Errorf("prometheus rule files = %v", prometheus.RuleFiles)
	}
	targets := map[string]string{}
	for _, sc := range prometheus.ScrapeConfigs {
		if len(sc.StaticConfigs) > 0 && len(sc.StaticConfigs[0].Targets) > 0 {
			targets[sc.JobName] = sc.StaticConfigs[0].Targets[0]
		}
	}
	if targets["nexo-api"] != "api:8080" {
		t.Errorf("prometheus api target = %q", targets["nexo-api"])
	}
	if targets["nexo-worker"] != "worker:9090" {
		t.Errorf("prometheus worker target = %q", targets["nexo-worker"])
	}

	var datasources struct {
		Datasources []struct {
			Name string `yaml:"name"`
			UID  string `yaml:"uid"`
			Type string `yaml:"type"`
			URL  string `yaml:"url"`
		} `yaml:"datasources"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(obs, "grafana/provisioning/datasources/datasources.yaml"))), &datasources); err != nil {
		t.Fatalf("parse datasources: %v", err)
	}
	byType := map[string]string{}
	for _, d := range datasources.Datasources {
		if d.UID == "" || d.URL == "" {
			t.Errorf("datasource %q incomplete: %+v", d.Name, d)
		}
		byType[d.Type] = d.URL
	}
	for typ, wantURL := range map[string]string{
		"prometheus": "http://prometheus:9090",
		"loki":       "http://loki:3100",
		"tempo":      "http://tempo:3200",
	} {
		if byType[typ] != wantURL {
			t.Errorf("datasource %s url = %q, want %q", typ, byType[typ], wantURL)
		}
	}

	dashboards, err := filepath.Glob(filepath.Join(obs, "grafana/dashboards/*.json"))
	if err != nil {
		t.Fatalf("glob dashboards: %v", err)
	}
	if len(dashboards) != 4 {
		t.Fatalf("dashboard count = %d, want 4: %v", len(dashboards), dashboards)
	}
	requiredDashboards := map[string]bool{"payments.json": false, "providers.json": false, "outbox.json": false, "reconciliation.json": false}
	for _, path := range dashboards {
		raw := readFile(t, path)
		var doc struct {
			UID    string `json:"uid"`
			Title  string `json:"title"`
			Panels []struct {
				Title   string `json:"title"`
				Targets []struct {
					Expr string `json:"expr"`
				} `json:"targets"`
			} `json:"panels"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Errorf("dashboard %s is not valid JSON: %v", filepath.Base(path), err)
			continue
		}
		if doc.UID == "" || doc.Title == "" || len(doc.Panels) == 0 {
			t.Errorf("dashboard %s incomplete: uid=%q title=%q panels=%d", filepath.Base(path), doc.UID, doc.Title, len(doc.Panels))
		}
		hasMetric := false
		for _, panel := range doc.Panels {
			if panel.Title == "" || len(panel.Targets) == 0 {
				t.Errorf("dashboard %s has incomplete panel: %+v", filepath.Base(path), panel)
			}
			for _, target := range panel.Targets {
				if strings.Contains(target.Expr, "nexo_") {
					hasMetric = true
				}
			}
		}
		if !hasMetric {
			t.Errorf("dashboard %s has no nexo metric query", filepath.Base(path))
		}
		if _, ok := requiredDashboards[filepath.Base(path)]; ok {
			requiredDashboards[filepath.Base(path)] = true
		}
	}
	for name, seen := range requiredDashboards {
		if !seen {
			t.Errorf("missing required dashboard %s", name)
		}
	}
}

func TestAlertRulesAndRuleTests(t *testing.T) {
	root := repoRoot(t)
	rulesPath := filepath.Join(root, "deploy/observability/prometheus/rules/nexo.rules.yml")
	var rules alertRuleFile
	if err := yaml.Unmarshal([]byte(readFile(t, rulesPath)), &rules); err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	required := map[string]bool{
		"NexoOutboxLagHigh":         false,
		"NexoUnknownPaymentsHigh":   false,
		"NexoProviderErrorRateHigh": false,
		"NexoBreakerOpen":           false,
		"NexoReconciliationFailed":  false,
	}
	annotations := map[string]map[string]string{}
	for _, group := range rules.Groups {
		for _, rule := range group.Rules {
			if _, ok := required[rule.Alert]; !ok {
				t.Errorf("unexpected alert %q", rule.Alert)
				continue
			}
			required[rule.Alert] = true
			if strings.TrimSpace(rule.Expr) == "" || rule.For == "" {
				t.Errorf("alert %s missing expr/for", rule.Alert)
			}
			if rule.Labels["severity"] == "" {
				t.Errorf("alert %s missing severity label", rule.Alert)
			}
			runbookURL := rule.Annotations["runbook_url"]
			if !strings.HasPrefix(runbookURL, "https://github.com/ricardober93/nexo/blob/main/docs/runbooks/") {
				t.Errorf("alert %s runbook_url = %q", rule.Alert, runbookURL)
				continue
			}
			runbookName := strings.TrimPrefix(runbookURL, "https://github.com/ricardober93/nexo/blob/main/docs/runbooks/")
			runbookPath := filepath.Join(root, "docs/runbooks", runbookName)
			content := readFile(t, runbookPath)
			for _, section := range []string{"## Diagnostico", "## Mitigacion", "## Verificación"} {
				if !strings.Contains(content, section) {
					t.Errorf("runbook %s missing section %q", runbookName, section)
				}
			}
			annotations[rule.Alert] = rule.Annotations
		}
	}
	for name, seen := range required {
		if !seen {
			t.Errorf("missing alert %q", name)
		}
	}

	var ruleTests struct {
		RuleFiles []string `yaml:"rule_files"`
		Tests     []struct {
			InputSeries []struct {
				Series string `yaml:"series"`
			} `yaml:"input_series"`
			AlertRuleTests []struct {
				EvalTime  string `yaml:"eval_time"`
				AlertName string `yaml:"alertname"`
				ExpAlerts []struct {
					ExpLabels      map[string]string `yaml:"exp_labels"`
					ExpAnnotations map[string]string `yaml:"exp_annotations"`
				} `yaml:"exp_alerts"`
			} `yaml:"alert_rule_test"`
		} `yaml:"tests"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(root, "deploy/observability/prometheus/rules/nexo.rules.test.yml"))), &ruleTests); err != nil {
		t.Fatalf("parse rule tests: %v", err)
	}
	if len(ruleTests.RuleFiles) == 0 || ruleTests.RuleFiles[0] != "nexo.rules.yml" {
		t.Errorf("rule test files = %v", ruleTests.RuleFiles)
	}
	tested := map[string]bool{}
	for _, test := range ruleTests.Tests {
		if len(test.InputSeries) == 0 {
			t.Error("rule test case has no input series")
		}
		for _, alertTest := range test.AlertRuleTests {
			if alertTest.EvalTime == "" || len(alertTest.ExpAlerts) == 0 {
				t.Errorf("incomplete alert test for %s", alertTest.AlertName)
			}
			tested[alertTest.AlertName] = true
			want := annotations[alertTest.AlertName]
			got := alertTest.ExpAlerts[0].ExpAnnotations
			for key, value := range want {
				if got[key] != value {
					t.Errorf("alert test %s annotation %s = %q, rule has %q", alertTest.AlertName, key, got[key], value)
				}
			}
		}
	}
	for name := range required {
		if !tested[name] {
			t.Errorf("alert %q has no promtool rule test", name)
		}
	}
}

func TestSLODocumentationCoversObjectives(t *testing.T) {
	root := repoRoot(t)
	doc := readFile(t, filepath.Join(root, "docs/architecture/slo.md"))
	for _, required := range []string{
		"SLI", "SLO", "Error budget", "ventana movil de 30 dias", "ventana movil de 7 dias",
		"p50", "p95", "p99", "nexo_http_requests_total",
		"nexo_internal_operation_duration_seconds_bucket",
		"nexo_provider_requests_total", "nexo_provider_request_duration_seconds_bucket",
		"nexo_outbox_oldest_age_seconds", "nexo_unknown_payments_total",
		"nexo_reconciliation_discrepancies_open",
	} {
		if !strings.Contains(doc, required) {
			t.Errorf("slo.md missing %q", required)
		}
	}
	for _, runbook := range []string{"outbox-lag.md", "unknown-payments.md", "provider-down.md", "reconciliation-discrepancies.md"} {
		if strings.TrimSpace(readFile(t, filepath.Join(root, "docs/runbooks", runbook))) == "" {
			t.Errorf("runbook %s is empty", runbook)
		}
	}
}

func toString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func containsPrefix(values []string, prefix string) bool {
	for _, value := range values {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}
