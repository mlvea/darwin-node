package observability

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
)

func TestFairnessSeriesAndBoundedLabels(t *testing.T) {
	m := NewMetrics()
	m.SetVMSlotsAllocatable(2)
	m.SetVMSlotInUse(0, 1)
	m.SetVMSlotInUse(1, 0)
	m.SetVMSlotInUse(3, 1)
	m.SetStage1Pulling(1)
	m.AddSlotOccupied("team-a", "0", "workload", 30)
	m.AddSlotOccupied("team-a", "2", "workload", 9)
	m.AddSlotOccupied("team-a", "0", "not-a-phase", 9)
	m.AddSlotOccupied("team-a", "0", "boot", 0)
	m.ObserveCacheLookup("hit_snapshot")
	m.ObserveCacheLookup("pod-name")
	m.ObserveBootToAdopt("cold", 1.25)
	m.ObserveBootToAdopt("restore", 4)
	m.ObserveBootToAdopt("other", 9)

	body := scrapeMetrics(t, m)
	for _, name := range []string{
		"darwin_node_vm_slots_allocatable",
		"darwin_node_vm_slots_in_use",
		"darwin_node_pods_stage1_pulling",
		"darwin_node_slot_occupied_seconds_total",
		"darwin_node_image_cache_lookups_total",
		"darwin_node_vm_boot_to_adopt_seconds",
		"darwin_node_image_pull_duration_seconds",
	} {
		if !strings.Contains(body, name) {
			t.Fatalf("missing %s\n%s", name, body)
		}
	}
	if strings.Contains(body, `slot="2"`) || strings.Contains(body, `slot="3"`) || strings.Contains(body, "not-a-phase") || strings.Contains(body, "pod-name") || strings.Contains(body, `mode="other"`) {
		t.Fatalf("unbounded label leaked:\n%s", body)
	}
	if got := gaugeValue(t, m, "darwin_node_vm_slots_allocatable", nil); got != 2 {
		t.Fatalf("allocatable %v", got)
	}
	if got := gaugeValue(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "0"}); got != 1 {
		t.Fatalf("slot 0 %v", got)
	}
	if got := gaugeValue(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "1"}); got != 0 {
		t.Fatalf("slot 1 %v", got)
	}
	if got := gaugeValue(t, m, "darwin_node_pods_stage1_pulling", nil); got != 1 {
		t.Fatalf("stage1 %v", got)
	}
	if got := counterValue(t, m, "darwin_node_slot_occupied_seconds_total", map[string]string{"pod_namespace": "team-a", "slot": "0", "phase": "workload"}); got != 30 {
		t.Fatalf("occupied %v", got)
	}
	if got := counterValue(t, m, "darwin_node_image_cache_lookups_total", map[string]string{"result": "hit_snapshot"}); got != 1 {
		t.Fatalf("lookup %v", got)
	}
	count, sum := histogramValue(t, m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "cold"})
	if count != 1 || sum != 1.25 {
		t.Fatalf("cold boot count %v sum %v", count, sum)
	}
	count, sum = histogramValue(t, m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "restore"})
	if count != 1 || sum != 4 {
		t.Fatalf("restore is reserved but must be a legal label: count %v sum %v", count, sum)
	}
}

func TestFairnessScrapeRunsOnHandler(t *testing.T) {
	m := NewMetrics()
	m.SetFairnessScrape(func() { m.SetStage1Pulling(4) })
	body := scrapeMetrics(t, m)
	if !strings.Contains(body, "darwin_node_pods_stage1_pulling 4") {
		t.Fatalf("scrape did not run:\n%s", body)
	}
}

func scrapeMetrics(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func gaugeValue(t *testing.T, m *Metrics, name string, labels map[string]string) float64 {
	t.Helper()
	for _, mt := range family(t, m, name) {
		if labelsMatch(mt, labels) && mt.Gauge != nil {
			return mt.Gauge.GetValue()
		}
	}
	t.Fatalf("gauge %s %v missing", name, labels)
	return 0
}

func counterValue(t *testing.T, m *Metrics, name string, labels map[string]string) float64 {
	t.Helper()
	for _, mt := range family(t, m, name) {
		if labelsMatch(mt, labels) && mt.Counter != nil {
			return mt.Counter.GetValue()
		}
	}
	t.Fatalf("counter %s %v missing", name, labels)
	return 0
}

func histogramValue(t *testing.T, m *Metrics, name string, labels map[string]string) (count uint64, sum float64) {
	t.Helper()
	for _, mt := range family(t, m, name) {
		if labelsMatch(mt, labels) && mt.Histogram != nil {
			return mt.Histogram.GetSampleCount(), mt.Histogram.GetSampleSum()
		}
	}
	t.Fatalf("histogram %s %v missing", name, labels)
	return 0, 0
}

func family(t *testing.T, m *Metrics, name string) []*dto.Metric {
	t.Helper()
	fams, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fams {
		if f.GetName() == name {
			return f.Metric
		}
	}
	t.Fatalf("family %s missing", name)
	return nil
}

func labelsMatch(mt *dto.Metric, want map[string]string) bool {
	if len(want) == 0 {
		return len(mt.Label) == 0
	}
	if len(mt.Label) != len(want) {
		return false
	}
	for _, l := range mt.Label {
		if want[l.GetName()] != l.GetValue() {
			return false
		}
	}
	return true
}
