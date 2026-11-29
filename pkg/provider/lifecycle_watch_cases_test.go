package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/vzcontract"
)

func TestPhaseBudgetMapping(t *testing.T) {
	h := &lifeHarness{deadlines: vzcontract.DefaultPhaseDeadlines()}
	h.op = lifeOp{Op: lifeCreate}
	if h.phaseBudget("step 0 create") != h.deadlines.ColdBoot {
		t.Fatalf("create %s", h.phaseBudget("step 0 create"))
	}
	h.op = lifeOp{Op: lifeRestart}
	if h.phaseBudget("step 1 restart") != h.deadlines.ColdBoot {
		t.Fatal("restart")
	}
	h.op = lifeOp{Op: lifeDelete}
	if h.phaseBudget("step 2 delete") != h.deadlines.StopVM {
		t.Fatal("delete")
	}
	h.op = lifeOp{Op: lifeDrain}
	if h.phaseBudget("step 3 drain") != h.deadlines.StopVM {
		t.Fatal("drain")
	}
	if h.phaseBudget("shutdown") != h.deadlines.StopVM {
		t.Fatal("shutdown")
	}
	h.op = lifeOp{Op: lifeCrash}
	if h.phaseBudget("step 4 crash") != 0 || h.phaseBudget("boot") != 0 {
		t.Fatal("control-plane steps must not take a hypervisor budget")
	}
	h.op = lifeOp{Op: lifeFail}
	if h.phaseBudget("step 5 failstart") != 0 {
		t.Fatal("failstart")
	}
}

func TestColdBootDeadlineUsesVirtualClock(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.DefaultPhaseDeadlines()
	d.ControlPlane = time.Second
	wall := time.Now()
	err := runPhased("create", d, d.ColdBoot, clk, func(context.Context) error { return nil }, func() error {
		return clk.Sleep(context.Background(), d.ColdBoot+time.Second)
	})
	if time.Since(wall) > time.Second {
		t.Fatalf("virtual overrun slept wall time %s", time.Since(wall))
	}
	if !errors.Is(err, errPhaseDeadline) {
		t.Fatalf("err %v, want phase deadline", err)
	}
}

func TestStopDeadlineUsesVirtualClock(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.DefaultPhaseDeadlines()
	d.ControlPlane = time.Second
	err := runPhased("delete", d, d.StopVM, clk, func(context.Context) error { return nil }, func() error {
		return clk.Sleep(context.Background(), d.StopVM+time.Second)
	})
	if !errors.Is(err, errPhaseDeadline) {
		t.Fatalf("err %v, want stop deadline", err)
	}
}

func TestColdBootWithinVirtualBudget(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.DefaultPhaseDeadlines()
	d.ControlPlane = time.Second
	wall := time.Now()
	err := runPhased("create", d, d.ColdBoot, clk, func(context.Context) error { return nil }, func() error {
		return clk.Sleep(context.Background(), 30*time.Second)
	})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(wall) > time.Second {
		t.Fatalf("in-budget boot slept %s", time.Since(wall))
	}
	if clk.Now().Sub(time.Unix(0, 0).UTC()) != 30*time.Second {
		t.Fatalf("clock %s", clk.Now())
	}
}

func TestControlPlaneTimeout(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.PhaseDeadlines{
		ControlPlane: 40 * time.Millisecond,
		ColdBoot:     time.Hour,
		StopVM:       time.Hour,
	}
	block := make(chan struct{})
	defer close(block)
	wall := time.Now()
	err := runPhased("step", d, d.ColdBoot, clk, func(context.Context) error {
		<-block
		return nil
	}, func() error {
		<-block
		return nil
	})
	if time.Since(wall) > time.Second {
		t.Fatalf("ping timeout took %s", time.Since(wall))
	}
	if !errors.Is(err, errDeadlock) {
		t.Fatalf("err %v, want control-plane watchdog", err)
	}
}

func TestSlowHypervisorWallAllowedWhenPingResponds(t *testing.T) {
	clk := wallBudgetClock{ManualClock: simvz.NewManualClock()}
	d := vzcontract.PhaseDeadlines{
		ControlPlane: 40 * time.Millisecond,
		ColdBoot:     90 * time.Second,
		StopVM:       15 * time.Second,
	}
	err := runPhased("create", d, d.ColdBoot, clk, func(context.Context) error {
		return nil
	}, func() error {
		time.Sleep(150 * time.Millisecond)
		return clk.Sleep(context.Background(), 30*time.Second)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestControlPlaneStepStillBounded(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.PhaseDeadlines{
		ControlPlane: 40 * time.Millisecond,
		ColdBoot:     time.Hour,
		StopVM:       time.Hour,
	}
	err := runPhased("boot", d, 0, clk, func(context.Context) error { return nil }, func() error {
		time.Sleep(150 * time.Millisecond)
		return nil
	})
	if !errors.Is(err, errDeadlock) {
		t.Fatalf("err %v, want control-plane bound on a non-hypervisor step", err)
	}
}

func TestManualClockStallIsControlPlaneDeadlock(t *testing.T) {
	clk := simvz.NewManualClock()
	d := vzcontract.PhaseDeadlines{
		ControlPlane: 40 * time.Millisecond,
		ColdBoot:     90 * time.Second,
		StopVM:       15 * time.Second,
	}
	block := make(chan struct{})
	defer close(block)
	err := runPhased("create", d, d.ColdBoot, clk, func(context.Context) error { return nil }, func() error {
		<-block
		return nil
	})
	if !errors.Is(err, errDeadlock) {
		t.Fatalf("err %v, want stall deadlock", err)
	}
}
