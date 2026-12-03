package observability

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// AdoptFailureReasons are the only label values for
// darwin_node_supervisor_adopt_failures_total. Anything else is recorded
// as "other" so a socket path or pod uid cannot become a series.
var AdoptFailureReasons = []string{
	"host_boot", "proc_gone", "fence", "attach", "inspect",
	"dial", "watch", "skew", "lost", "lease", "other",
}

// HostConfigMetrics is the rollout telemetry registered on the process
// registry. Pod termination counts are not here: the phase write lives
// in pkg/engine/teardown.go, which the unmerged pod-lifecycle change
// also edits.
//
// TODO(pod-terminations): register darwin_node_pod_terminations_total
// with outcome succeeded|guest_nonzero_exit|infra_error and a bounded
// reason once that teardown hunk is free. Do not add the series until
// it is incremented, or a canary gate will read a silent zero.
type HostConfigMetrics struct {
	Adopt   *prometheus.CounterVec
	Current prometheus.Gauge
}

// NewHostConfigMetrics registers the counters on reg.
func NewHostConfigMetrics(reg prometheus.Registerer) *HostConfigMetrics {
	m := &HostConfigMetrics{
		Adopt: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "darwin_node_supervisor_adopt_failures_total",
			Help: "supervisor Adopt or Recover failures. reason is a bounded class, not the error text.",
		}, []string{"reason"}),
		Current: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "darwin_node_host_config_current",
			Help: "1 when node condition HostConfigCurrent is True, otherwise 0.",
		}),
	}
	reg.MustRegister(m.Adopt, m.Current)
	return m
}

var processHost atomic.Pointer[HostConfigMetrics]

// RegisterHostConfig installs m's collectors as the process-wide series
// NoteSupervisorAdoptFailure and SetHostConfigCurrent update.
func RegisterHostConfig(reg prometheus.Registerer) *HostConfigMetrics {
	m := NewHostConfigMetrics(reg)
	processHost.Store(m)
	return m
}

// NoteSupervisorAdoptFailure increments the adopt-failure counter when
// the process registry has been installed. reason is constrained to
// AdoptFailureReasons.
func NoteSupervisorAdoptFailure(reason string) {
	m := processHost.Load()
	if m == nil {
		return
	}
	m.Adopt.WithLabelValues(boundReason(reason)).Inc()
}

// SetHostConfigCurrent sets the gauge. Values other than 0 or 1 are clamped.
func SetHostConfigCurrent(v float64) {
	m := processHost.Load()
	if m == nil {
		return
	}
	if v != 0 {
		v = 1
	}
	m.Current.Set(v)
}

func boundReason(reason string) string {
	for _, ok := range AdoptFailureReasons {
		if reason == ok {
			return reason
		}
	}
	return "other"
}
