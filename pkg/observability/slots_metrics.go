package observability

import (
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

// Fairness series. darwin_node_image_pull_duration_seconds already exists
// as Metrics.PullDuration and is not registered again. It counts downloads
// only; cache hits do not observe it.
//
// darwin_node_vm_boot_duration_seconds is VM Start wall time.
// darwin_node_vm_boot_to_adopt_seconds is Start commit until the guest
// agent is ready. mode=restore is accepted and reserved; the engine does
// not emit it.
const (
	slotPhaseBoot     = "boot"
	slotPhaseWorkload = "workload"
	slotPhaseTeardown = "teardown"
)

type fairnessCollectors struct {
	alloc    prometheus.Gauge
	inUse    *prometheus.GaugeVec
	stage1   prometheus.Gauge
	occupied *prometheus.CounterVec
	lookups  *prometheus.CounterVec
	boot     *prometheus.HistogramVec
}

func registerFairness(reg *prometheus.Registry) *fairnessCollectors {
	f := &fairnessCollectors{
		alloc: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "darwin_node_vm_slots_allocatable",
			Help: "VM slots this node can hold. One is one macOS VM.",
		}),
		inUse: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "darwin_node_vm_slots_in_use",
			Help: "1 when slot index 0 or 1 is held, otherwise 0. Includes warm-pool holders.",
		}, []string{"slot"}),
		stage1: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "darwin_node_pods_stage1_pulling",
			Help: "Bound pods pulling an image without a VM slot.",
		}),
		occupied: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "darwin_node_slot_occupied_seconds_total",
			Help: "Seconds a namespace held a VM slot. phase is boot, workload, or teardown. Pod names are not a label.",
		}, []string{"pod_namespace", "slot", "phase"}),
		lookups: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "darwin_node_image_cache_lookups_total",
			Help: "Image cache lookups. result is hit_snapshot, hit_warm, or miss_pull.",
		}, []string{"result"}),
		boot: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "darwin_node_vm_boot_to_adopt_seconds",
			Help:    "Time from a committed VM Start to guest-agent ready. mode is cold or restore. restore is reserved.",
			Buckets: prometheus.ExponentialBuckets(0.05, 2, 16),
		}, []string{"mode"}),
	}
	reg.MustRegister(f.alloc, f.inUse, f.stage1, f.occupied, f.lookups, f.boot)
	return f
}

// SetFairnessScrape installs fn, called at the start of a /metrics request
// so gauges are current. fn must not call the metrics handler.
func (m *Metrics) SetFairnessScrape(fn func()) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.fairScrape = fn
	m.mu.Unlock()
}

// SetVMSlotsAllocatable sets darwin_node_vm_slots_allocatable.
func (m *Metrics) SetVMSlotsAllocatable(v float64) {
	if m == nil || m.fair == nil {
		return
	}
	m.fair.alloc.Set(v)
}

// SetVMSlotInUse sets darwin_node_vm_slots_in_use for slot 0 or 1.
func (m *Metrics) SetVMSlotInUse(slot int, v float64) {
	if m == nil || m.fair == nil {
		return
	}
	label := slotLabel(slot)
	if label == "" {
		return
	}
	m.fair.inUse.WithLabelValues(label).Set(v)
}

// SetStage1Pulling sets darwin_node_pods_stage1_pulling.
func (m *Metrics) SetStage1Pulling(v float64) {
	if m == nil || m.fair == nil {
		return
	}
	m.fair.stage1.Set(v)
}

// AddSlotOccupied adds seconds to darwin_node_slot_occupied_seconds_total.
// slot is "0" or "1". phase is boot, workload, or teardown. Non-positive
// seconds and any other label are ignored so the series cannot grow.
func (m *Metrics) AddSlotOccupied(namespace, slot, phase string, seconds float64) {
	if m == nil || m.fair == nil || seconds <= 0 {
		return
	}
	if slot != "0" && slot != "1" {
		return
	}
	if phase != slotPhaseBoot && phase != slotPhaseWorkload && phase != slotPhaseTeardown {
		return
	}
	m.fair.occupied.WithLabelValues(cleanNamespace(namespace), slot, phase).Add(seconds)
}

// ObserveCacheLookup increments darwin_node_image_cache_lookups_total.
// result must be hit_snapshot, hit_warm, or miss_pull.
func (m *Metrics) ObserveCacheLookup(result string) {
	if m == nil || m.fair == nil {
		return
	}
	switch result {
	case "hit_snapshot", "hit_warm", "miss_pull":
	default:
		return
	}
	m.fair.lookups.WithLabelValues(result).Inc()
}

// ObserveBootToAdopt records darwin_node_vm_boot_to_adopt_seconds.
// mode is cold or restore. The engine emits cold only.
func (m *Metrics) ObserveBootToAdopt(mode string, seconds float64) {
	if m == nil || m.fair == nil {
		return
	}
	if mode != "cold" && mode != "restore" {
		return
	}
	if seconds < 0 {
		seconds = 0
	}
	m.fair.boot.WithLabelValues(mode).Observe(seconds)
}

func slotLabel(slot int) string {
	switch slot {
	case 0:
		return "0"
	case 1:
		return "1"
	default:
		return ""
	}
}

func cleanNamespace(ns string) string {
	if ns == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range ns {
		if r == '"' || r == '\\' || r == '\n' || r < 0x20 {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 63 {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
