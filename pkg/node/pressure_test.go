package node

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestVMPressureLevelMapping(t *testing.T) {
	if memoryStatusPressured(0) || memoryStatusPressured(vmPressureNormal) {
		t.Fatal("normal level was treated as pressure")
	}
	for _, level := range []int{vmPressureWarn, vmPressureCritical, 3, 8} {
		if !memoryStatusPressured(level) {
			t.Fatalf("level %d was not pressure", level)
		}
	}
}

func TestPingMemoryPressureFromVMLevel(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	p.Probe = func(context.Context) (Host, error) {
		h := healthyInv().Host
		h.MemoryUsedFrac = 0.1
		h.DiskUsedFrac = 0.1
		return h, nil
	}
	p.MemoryLevel = func(context.Context) (int, error) {
		return vmPressureCritical, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := mustCond(t, p, corev1.NodeMemoryPressure)
	if c.Status != corev1.ConditionTrue || c.Reason != ReasonVMPressureLevel {
		t.Fatalf("MemoryPressure %+v", c)
	}

	p.MemoryLevel = func(context.Context) (int, error) {
		return vmPressureNormal, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = mustCond(t, p, corev1.NodeMemoryPressure)
	if c.Status != corev1.ConditionFalse {
		t.Fatalf("normal level left MemoryPressure %+v", c)
	}

	p.Probe = func(context.Context) (Host, error) {
		h := healthyInv().Host
		h.MemoryUsedFrac = 0.95
		return h, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = mustCond(t, p, corev1.NodeMemoryPressure)
	if c.Status != corev1.ConditionTrue || c.Reason != "MemoryPressure" {
		t.Fatalf("used-fraction pressure %+v", c)
	}
}

func TestPingDiskPressureFromImageCacheWatermark(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	p.CacheDir = t.TempDir()
	p.Probe = func(context.Context) (Host, error) {
		h := healthyInv().Host
		h.DiskUsedFrac = 0.1
		h.MemoryUsedFrac = 0.1
		return h, nil
	}
	p.CacheDiskUsed = func(context.Context, string) (float64, error) {
		return 0.85, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := mustCond(t, p, corev1.NodeDiskPressure)
	if c.Status != corev1.ConditionTrue || c.Reason != ReasonImageCacheWatermark {
		t.Fatalf("watermark pressure %+v", c)
	}

	p.CacheDiskUsed = func(context.Context, string) (float64, error) {
		return 0.849, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = mustCond(t, p, corev1.NodeDiskPressure)
	if c.Status != corev1.ConditionFalse {
		t.Fatalf("below watermark %+v", c)
	}

	p.Probe = func(context.Context) (Host, error) {
		h := healthyInv().Host
		h.DiskUsedFrac = 0.95
		return h, nil
	}
	p.CacheDiskUsed = func(context.Context, string) (float64, error) {
		return 0.1, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = mustCond(t, p, corev1.NodeDiskPressure)
	if c.Status != corev1.ConditionTrue || c.Reason != "DiskPressure" {
		t.Fatalf("host disk fraction %+v", c)
	}

	// The watermark is the configured image GC high threshold, not a fixed 85.
	inv := p.Inventory()
	inv.Cfg.ImageGCHigh = 90
	inv.CacheUsed = 0.85
	inv.CacheUsedSet = true
	inv.Host.DiskUsedFrac = 0.1
	inv.ProbeFailed = ""
	st, reason, _ := diskOnly(inv)
	if st != corev1.ConditionFalse || reason == ReasonImageCacheWatermark {
		t.Fatalf("85%% used against a 90%% watermark: %s %s", st, reason)
	}
}

func diskOnly(inv Inventory) (corev1.ConditionStatus, string, string) {
	_, _, _, st, reason, msg := hostPressure(inv)
	return st, reason, msg
}

func TestPingProbeFailureIgnoresPressureLevel(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	p.Probe = func(context.Context) (Host, error) {
		return Host{}, errors.New("disk probe: disk unavailable")
	}
	p.MemoryLevel = func(context.Context) (int, error) {
		return vmPressureCritical, nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := mustCond(t, p, corev1.NodeMemoryPressure)
	if c.Status != corev1.ConditionUnknown {
		t.Fatalf("probe failure MemoryPressure %+v", c)
	}
}

func TestPingPublishesInjectedShape(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	p.Probe = func(context.Context) (Host, error) {
		return healthyInv().Host, nil
	}
	p.CPUBrand = func(context.Context) (string, error) {
		return "Apple M4 Pro", nil
	}
	p.MacOSVersion = func(context.Context) (string, error) {
		return "26.0.1", nil
	}
	if err := p.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := p.nodeSnapshot()
	if n.Labels[LabelCPUModel] != "apple-m4-pro" {
		t.Fatalf("cpu-model %q", n.Labels[LabelCPUModel])
	}
	if n.Labels[LabelHostMacOSMajor] != "26" {
		t.Fatalf("host-macos-major %q", n.Labels[LabelHostMacOSMajor])
	}
}

func TestStatfsUsedFraction(t *testing.T) {
	got, err := statfsUsedFraction(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got < 0 || got > 1 {
		t.Fatalf("used fraction %v", got)
	}
}

func mustCond(t *testing.T, p *StatusProvider, typ corev1.NodeConditionType) corev1.NodeCondition {
	t.Helper()
	c, ok := conditionByType(Conditions(p.Inventory()), typ)
	if !ok {
		t.Fatalf("missing %s", typ)
	}
	return c
}
