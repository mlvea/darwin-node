package provider

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/vzcontract"
)

// errPhaseDeadline is a hypervisor phase that spent more than its budget
// on the SimVZ virtual clock (or on the wall, when the clock says the
// phase occupies wall time). Shutdown still runs: the step returned.
var errPhaseDeadline = errors.New("hypervisor phase deadline")

// phaseClock is the part of simvz.Clock the watchdog reads. Wall is 0 on
// a manual clock, so a logical overrun does not sleep the fuzzer.
type phaseClock interface {
	Now() time.Time
	Wall(time.Duration) time.Duration
}

// wallBudgetClock is a manual clock whose Wall reports the full logical
// duration, the way a hardware run spends wall time, without sleeping it.
type wallBudgetClock struct {
	*simvz.ManualClock
}

func (wallBudgetClock) Wall(d time.Duration) time.Duration { return d }

func (h *lifeHarness) effectiveDeadlines() vzcontract.PhaseDeadlines {
	if h == nil || h.deadlines == (vzcontract.PhaseDeadlines{}) {
		return vzcontract.DefaultPhaseDeadlines()
	}
	return h.deadlines
}

func (h *lifeHarness) phaseBudget(label string) time.Duration {
	d := h.effectiveDeadlines()
	if strings.HasPrefix(label, "shutdown") {
		return d.StopVM
	}
	if !strings.HasPrefix(label, "step") {
		return 0
	}
	switch h.op.Op {
	case lifeCreate, lifeRestart:
		return d.ColdBoot
	case lifeDelete, lifeDrain:
		return d.StopVM
	default:
		return 0
	}
}

func (h *lifeHarness) clock() simvz.Clock {
	if h.simClk == nil {
		h.simClk = simvz.NewManualClock()
	}
	return h.simClk
}

func (h *lifeHarness) ctrlPing(ctx context.Context) error {
	if h == nil {
		return nil
	}
	p := h.prov.Load()
	if p == nil {
		return nil
	}
	_, err := p.GetPods(ctx)
	return err
}

// runWatched runs fn with two budgets. A control-plane ping must return
// within PhaseDeadlines.ControlPlane of wall time. Cold boot and StopVM
// are limited on the SimVZ clock, so the fuzzer stays fast.
func (h *lifeHarness) runWatched(label string, fn func() error) error {
	return runPhased(label, h.effectiveDeadlines(), h.phaseBudget(label), h.clock(), h.ctrlPing, fn)
}

func runPhased(label string, d vzcontract.PhaseDeadlines, phase time.Duration, clock phaseClock, ping func(context.Context) error, fn func() error) error {
	if d.ControlPlane <= 0 {
		return fmt.Errorf("%s: control-plane budget is zero", label)
	}
	ctx, cancel := context.WithCancel(context.Background())

	errc := make(chan error, 1)
	fnDone := make(chan struct{})

	var helpers sync.WaitGroup
	pingc := make(chan error, 1)
	phasec := make(chan error, 1)
	stallc := make(chan error, 1)
	stepc := make(chan error, 1)

	// Sample the virtual start before fn runs. A manual-clock sleep can
	// advance past the budget and return before this function is scheduled
	// again. Recording startV after that sleep makes the overrun look like
	// zero, so the deadline is missed (err nil, want phase deadline).
	var startV time.Time
	if clock != nil {
		startV = clock.Now()
	}
	go func() {
		defer close(fnDone)
		defer func() {
			if rec := recover(); rec != nil {
				errc <- fmt.Errorf("%s panic: %v\n%s", label, rec, debug.Stack())
			}
		}()
		errc <- fn()
	}()

	helpers.Add(1)
	go func() {
		defer helpers.Done()
		deliver(ctx, pingc, watchControlPlane(ctx, d.ControlPlane, ping))
	}()
	if phase > 0 {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			deliver(ctx, phasec, watchPhase(ctx, phase, clock, startV))
		}()
	}
	if phase == 0 {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			deliver(ctx, stepc, watchWall(ctx, d.ControlPlane))
		}()
	}
	if phase > 0 && (clock == nil || clock.Wall(phase) == 0) {
		helpers.Add(1)
		go func() {
			defer helpers.Done()
			deliver(ctx, stallc, watchStall(ctx, d.ControlPlane, clock, startV))
		}()
	}

	defer func() {
		cancel()
		helpers.Wait()
		join := time.NewTimer(200 * time.Millisecond)
		defer join.Stop()
		select {
		case <-fnDone:
		case <-join.C:
		}
	}()

	for {
		select {
		case err := <-errc:
			if over, budget := phaseOver(phase, clock, startV); over {
				if err != nil {
					return fmt.Errorf("%s %w (%s): %v", label, errPhaseDeadline, budget, err)
				}
				return fmt.Errorf("%s %w (%s)", label, errPhaseDeadline, budget)
			}
			return err
		case err := <-pingc:
			if err != nil {
				return fmt.Errorf("%s %w (%s)\n%s", label, err, d.ControlPlane, allStacks())
			}
		case err := <-phasec:
			if err != nil {
				return fmt.Errorf("%s %w (%s)\n%s", label, err, phase, allStacks())
			}
		case err := <-stallc:
			if err != nil {
				return fmt.Errorf("%s %w (%s)\n%s", label, err, d.ControlPlane, allStacks())
			}
		case err := <-stepc:
			if err != nil {
				return fmt.Errorf("%s %w (%s)\n%s", label, err, d.ControlPlane, allStacks())
			}
		}
	}
}

func deliver(ctx context.Context, ch chan<- error, err error) {
	select {
	case ch <- err:
	case <-ctx.Done():
	}
}

func watchWall(ctx context.Context, budget time.Duration) error {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil
	case <-timer.C:
		return errDeadlock
	}
}

func watchStall(ctx context.Context, budget time.Duration, clock phaseClock, start time.Time) error {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil
	case <-timer.C:
		if clock != nil && clock.Now().Sub(start) > 0 {
			return nil
		}
		return errDeadlock
	}
}

func phaseOver(phase time.Duration, clock phaseClock, start time.Time) (bool, time.Duration) {
	if phase <= 0 || clock == nil {
		return false, phase
	}
	return clock.Now().Sub(start) > phase, phase
}

func watchPhase(ctx context.Context, phase time.Duration, clock phaseClock, start time.Time) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	var wall <-chan time.Time
	if clock != nil {
		if w := clock.Wall(phase); w > 0 {
			timer := time.NewTimer(w)
			defer timer.Stop()
			wall = timer.C
		}
	}
	for {
		if clock != nil && clock.Now().Sub(start) > phase {
			return errPhaseDeadline
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wall:
			return errPhaseDeadline
		case <-tick.C:
		}
	}
}

func watchControlPlane(ctx context.Context, budget time.Duration, ping func(context.Context) error) error {
	if ping == nil {
		<-ctx.Done()
		return nil
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		sig := make(chan struct{})
		go func() {
			defer close(sig)
			_ = ping(ctx)
		}()
		timer := time.NewTimer(budget)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-sig:
			timer.Stop()
		case <-timer.C:
			return errDeadlock
		}
		pace := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			pace.Stop()
			return nil
		case <-pace.C:
		}
	}
}
