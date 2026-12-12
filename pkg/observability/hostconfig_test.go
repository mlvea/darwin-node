package observability

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestHostConfigMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewHostConfigMetrics(reg)
	m.Adopt.WithLabelValues("fence").Inc()
	m.Adopt.WithLabelValues("dial").Inc()
	m.Adopt.WithLabelValues("dial").Inc()
	m.Current.Set(1)

	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP darwin_node_host_config_current 1 when node condition HostConfigCurrent is True, otherwise 0.
# TYPE darwin_node_host_config_current gauge
darwin_node_host_config_current 1
# HELP darwin_node_supervisor_adopt_failures_total supervisor Adopt or Recover failures. reason is a bounded class, not the error text.
# TYPE darwin_node_supervisor_adopt_failures_total counter
darwin_node_supervisor_adopt_failures_total{reason="dial"} 2
darwin_node_supervisor_adopt_failures_total{reason="fence"} 1
`), "darwin_node_host_config_current", "darwin_node_supervisor_adopt_failures_total"); err != nil {
		t.Fatal(err)
	}
}

func TestHostConfigReasonIsBounded(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := RegisterHostConfig(reg)
	NoteSupervisorAdoptFailure("fence")
	NoteSupervisorAdoptFailure("/var/run/secret-socket")
	SetHostConfigCurrent(0.4)
	if got := testutil.ToFloat64(m.Adopt.WithLabelValues("other")); got != 1 {
		t.Fatalf("other %v", got)
	}
	if got := testutil.ToFloat64(m.Adopt.WithLabelValues("fence")); got != 1 {
		t.Fatalf("fence %v", got)
	}
	if got := testutil.ToFloat64(m.Current); got != 1 {
		t.Fatalf("gauge %v", got)
	}
}
