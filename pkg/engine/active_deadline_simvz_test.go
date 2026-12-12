package engine

import (
	"context"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime/simvz"

	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
)

// TestSimVZActiveDeadlineStopsVM boots a simulated guest and stops it when
// the virtual clock reaches the ceiling. The Apple Virtualization.framework
// path is not run here.
func TestSimVZActiveDeadlineStopsVM(t *testing.T) {
	bin, err := simvz.GuestAgentBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	setCeiling(t, 90*time.Minute)
	leaks := goleak.IgnoreCurrent()
	before := simFDBefore(t)
	e, rt := simEngine(t, simvz.Options{GuestBinary: bin})
	defer finishSimPod(t, e, "sim-deadline", before, leaks)
	origin := time.Unix(1_700_000_000, 0).UTC()
	clk := NewVirtualClock(origin)
	e.SetVirtualClockForTest(clk)
	pod := samplePod("sim-deadline", "uid-sim-deadline")
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
	if rt.Running() != 1 || e.Slots().Used() != 1 {
		t.Fatalf("running=%d slots=%d", rt.Running(), e.Slots().Used())
	}
	clk.Advance(90*time.Minute - time.Nanosecond)
	if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase != corev1.PodRunning || rt.Running() != 1 {
		t.Fatalf("sim guest died early: %+v running=%d", p.Status, rt.Running())
	}
	clk.Advance(time.Nanosecond)
	waitDeadline(t, e, pod.Name, e.Slots(), rt.Running)
}
