package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/observability"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"

	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
)

func applyFairness(m *observability.Metrics) func(FairnessUpdate) {
	return func(u FairnessUpdate) {
		m.SetVMSlotsAllocatable(u.Allocatable)
		m.SetVMSlotInUse(0, u.SlotInUse[0])
		m.SetVMSlotInUse(1, u.SlotInUse[1])
		m.SetStage1Pulling(u.Stage1Pulling)
		for _, s := range u.Occupied {
			m.AddSlotOccupied(s.Namespace, s.Slot, s.Phase, s.Seconds)
		}
		for _, b := range u.BootToAdopt {
			m.ObserveBootToAdopt(b.Mode, b.Seconds)
		}
		for _, result := range u.CacheLookups {
			m.ObserveCacheLookup(result)
		}
	}
}

func TestStage1PullingDoesNotHoldASlot(t *testing.T) {
	inner := fake.New()
	rt := &countRT{Runtime: inner}
	e, _ := clockedEngine(t, rt, nil)
	m := observability.NewMetrics()
	e.SetFairnessSink(applyFairness(m))

	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	pull := &gatePuller{
		img:     writeTinyImage(t),
		entered: make(chan struct{}),
		release: release,
		slots:   func() int { return e.slots.Used() },
		creates: func() int { return int(rt.creates.Load()) },
	}
	e.puller = pull
	pod := samplePod("stage", "uid-stage")
	pod.Namespace = "team-a"
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pull.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pull did not start")
	}
	e.SampleFairness()
	if got := promGauge(t, m, "darwin_node_pods_stage1_pulling", nil); got != 1 {
		t.Fatalf("stage1 %v, want 1", got)
	}
	if promGauge(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "0"}) != 0 ||
		promGauge(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "1"}) != 0 {
		t.Fatal("a pulling pod held a slot")
	}
	if promGauge(t, m, "darwin_node_vm_slots_allocatable", nil) != 2 {
		t.Fatal("allocatable")
	}
	once.Do(func() { close(release) })
	waitPhase(t, e, "team-a", "stage", corev1.PodRunning)
	e.SampleFairness()
	if got := promGauge(t, m, "darwin_node_pods_stage1_pulling", nil); got != 0 {
		t.Fatalf("stage1 after pull %v", got)
	}
	if promGauge(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "0"})+
		promGauge(t, m, "darwin_node_vm_slots_in_use", map[string]string{"slot": "1"}) != 1 {
		t.Fatal("running pod should hold one slot")
	}
}

func TestSlotMetricsFollowVirtualClock(t *testing.T) {
	rt := &flakyDialRuntime{Runtime: fake.New()}
	rt.left.Store(1)
	e, clk := clockedEngine(t, rt, nil)
	m := observability.NewMetrics()
	e.SetFairnessSink(applyFairness(m))

	pod := samplePod("not-a-label", "uid-fair-metric")
	pod.Namespace = "team-a"
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitArmed(t, e, clk, "team-a", "not-a-label", 1)
	clk.Advance(time.Second)
	waitPhase(t, e, "team-a", "not-a-label", corev1.PodRunning)

	count, sum := promHist(t, m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "cold"})
	if count != 1 || sum < 0.9 || sum > 1.1 {
		t.Fatalf("cold boot-to-adopt count %v sum %v, want 1s", count, sum)
	}
	if _, _, ok := promHistOptional(m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "restore"}); ok {
		t.Fatal("engine emitted mode=restore")
	}
	boot := promCounter(t, m, "darwin_node_slot_occupied_seconds_total", map[string]string{
		"pod_namespace": "team-a", "slot": "0", "phase": "boot",
	})
	if boot < 0.9 || boot > 1.1 {
		t.Fatalf("boot occupied %v, want 1s", boot)
	}

	clk.Advance(30 * time.Second)
	e.SampleFairness()
	work := promCounter(t, m, "darwin_node_slot_occupied_seconds_total", map[string]string{
		"pod_namespace": "team-a", "slot": "0", "phase": "workload",
	})
	if work < 29.9 || work > 30.1 {
		t.Fatalf("workload occupied %v, want 30s", work)
	}
	body := promText(t, m)
	if strings.Contains(body, "not-a-label") || strings.Contains(body, "uid-fair-metric") {
		t.Fatalf("pod identity leaked into metrics:\n%s", body)
	}
}

func TestWarmAdoptIsHitWarmWithoutColdSample(t *testing.T) {
	e, _, _ := warmEngine(t, 2, 1, warmImg)
	waitFor(t, "warm VM", func() bool { return e.warm.len() == 1 })
	m := observability.NewMetrics()
	e.SetFairnessSink(applyFairness(m))
	pod := samplePod("hot", "uid-hot-metric")
	pod.Spec.Containers[0].Image = warmImg
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "hot", corev1.PodRunning)
	e.SampleFairness()
	got := promCounter(t, m, "darwin_node_image_cache_lookups_total", map[string]string{"result": "hit_warm"})
	if got != 1 {
		t.Fatalf("hit_warm %v, want 1", got)
	}
	if _, _, ok := promHistOptional(m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "cold"}); ok {
		t.Fatal("warm adopt recorded a cold boot-to-adopt sample")
	}
	if _, _, ok := promHistOptional(m, "darwin_node_vm_boot_to_adopt_seconds", map[string]string{"mode": "restore"}); ok {
		t.Fatal("warm adopt recorded mode=restore")
	}
}

func TestSlotOccupancyPhases(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0).UTC()
	tr, deltas := advanceOcc(nil, t0, true, "team-a", phaseBoot, 0)
	if len(deltas) != 0 || tr == nil {
		t.Fatalf("baseline %+v deltas %v", tr, deltas)
	}
	tr, deltas = advanceOcc(tr, t0, true, "team-a", phaseBoot, 0)
	if len(deltas) != 0 {
		t.Fatalf("clock did not move and still added %+v", deltas)
	}
	tr, deltas = advanceOcc(tr, t0.Add(2*time.Second), true, "team-a", phaseWorkload, 0)
	if len(deltas) != 1 || deltas[0].Phase != phaseBoot || deltas[0].Seconds != 2 || deltas[0].Namespace != "team-a" || deltas[0].Slot != "0" {
		t.Fatalf("boot interval %+v", deltas)
	}
	tr, deltas = advanceOcc(tr, t0.Add(5*time.Second), true, "team-a", phaseTeardown, 0)
	if len(deltas) != 1 || deltas[0].Phase != phaseWorkload || deltas[0].Seconds != 3 {
		t.Fatalf("workload interval %+v", deltas)
	}
	tr, deltas = advanceOcc(tr, t0.Add(9*time.Second), true, "team-a", phaseTeardown, 0)
	if len(deltas) != 1 || deltas[0].Phase != phaseTeardown || deltas[0].Seconds != 4 {
		t.Fatalf("teardown interval %+v", deltas)
	}
	tr, deltas = advanceOcc(tr, t0.Add(10*time.Second), false, "team-a", "", -1)
	if tr != nil || len(deltas) != 1 || deltas[0].Phase != phaseTeardown || deltas[0].Seconds != 1 {
		t.Fatalf("release %+v track %v", deltas, tr)
	}
}

func waitArmed(t *testing.T, e *Engine, clk *manualClock, ns, name string, slots int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p, err := e.Get(ns, name)
		if err == nil && p.Status.Phase == corev1.PodFailed {
			t.Fatalf("start failed: %s", p.Status.Message)
		}
		if clk.armed() {
			if e.slots.Used() != slots {
				t.Fatalf("slots %d, want %d", e.slots.Used(), slots)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("clock was not armed")
}

func promText(t *testing.T, m *observability.Metrics) string {
	t.Helper()
	fams, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, f := range fams {
		b = append(b, []byte(f.GetName())...)
		for _, mt := range f.Metric {
			for _, l := range mt.Label {
				b = append(b, []byte(l.GetName()+"="+l.GetValue())...)
			}
		}
	}
	return string(b)
}

func promGauge(t *testing.T, m *observability.Metrics, name string, labels map[string]string) float64 {
	t.Helper()
	for _, mt := range promFamily(t, m, name) {
		if promLabels(mt, labels) && mt.Gauge != nil {
			return mt.Gauge.GetValue()
		}
	}
	return 0
}

func promCounter(t *testing.T, m *observability.Metrics, name string, labels map[string]string) float64 {
	t.Helper()
	for _, mt := range promFamily(t, m, name) {
		if promLabels(mt, labels) && mt.Counter != nil {
			return mt.Counter.GetValue()
		}
	}
	t.Fatalf("counter %s %v missing", name, labels)
	return 0
}

func promHist(t *testing.T, m *observability.Metrics, name string, labels map[string]string) (uint64, float64) {
	t.Helper()
	count, sum, ok := promHistOptional(m, name, labels)
	if !ok {
		t.Fatalf("histogram %s %v missing", name, labels)
	}
	return count, sum
}

func promHistOptional(m *observability.Metrics, name string, labels map[string]string) (uint64, float64, bool) {
	fams, err := m.Registry.Gather()
	if err != nil {
		return 0, 0, false
	}
	for _, f := range fams {
		if f.GetName() != name {
			continue
		}
		for _, mt := range f.Metric {
			if promLabels(mt, labels) && mt.Histogram != nil && mt.Histogram.GetSampleCount() > 0 {
				return mt.Histogram.GetSampleCount(), mt.Histogram.GetSampleSum(), true
			}
		}
	}
	return 0, 0, false
}

func promFamily(t *testing.T, m *observability.Metrics, name string) []*dto.Metric {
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
	return nil
}

func promLabels(mt *dto.Metric, want map[string]string) bool {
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
