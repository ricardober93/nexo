package providers

import "github.com/ricardober93/nexo/internal/platform/resilience"

// Metrics is the observed health snapshot of one provider.
type Metrics struct {
	SuccessRate  float64
	LatencyP95Ms int
	HasTraffic   bool
	CircuitOpen  bool
	CircuitState string
}

// GuardMetrics adapts a resilience Guard snapshot to the routing health port.
type GuardMetrics struct {
	Guard *resilience.Guard
}

// Metrics returns the observed metrics and breaker state of one provider.
func (g GuardMetrics) Metrics(providerID string) Metrics {
	if g.Guard == nil {
		return Metrics{}
	}
	health := g.Guard.Snapshot(providerID)
	return Metrics{
		SuccessRate:  health.SuccessRate,
		LatencyP95Ms: health.LatencyP95Ms,
		HasTraffic:   health.HasTraffic,
		CircuitOpen:  health.State == resilience.StateOpen,
		CircuitState: health.State,
	}
}
