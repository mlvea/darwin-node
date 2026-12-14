package engine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
)

func disruptionCond(p *corev1.Pod) (corev1.PodCondition, bool) {
	if p == nil {
		return corev1.PodCondition{}, false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.DisruptionTarget {
			return c, true
		}
	}
	return corev1.PodCondition{}, false
}

type permanentStartErr struct{ error }

func (permanentStartErr) Permanent() bool { return true }

type permStartRuntime struct {
	*fake.Runtime
}

func (r *permStartRuntime) Create(ctx context.Context, spec types.VMSpec) (runtime.Machine, error) {
	m, err := r.Runtime.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &permStartMachine{Machine: m}, nil
}

type permStartMachine struct{ runtime.Machine }

func (m *permStartMachine) Start(context.Context) error {
	return permanentStartErr{errors.New("vz start failed")}
}

func TestVMStartFailureSetsDisruptionTarget(t *testing.T) {
	rt := &permStartRuntime{Runtime: fake.New()}
	e := sidecarEngine(t, rt, sidecar.None{})
	if err := e.Create(context.Background(), samplePod("boot", "uid-boot-fail"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "boot", corev1.PodFailed)
	c, ok := disruptionCond(p)
	if !ok || c.Status != corev1.ConditionTrue || c.Reason != ReasonDisruptionVMStartFailed {
		t.Fatalf("disruption %+v", c)
	}
	if !strings.Contains(c.Message, "podFailurePolicy") || !strings.Contains(c.Message, "DisruptionTarget") {
		t.Fatalf("message %q", c.Message)
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slots=%d", e.slots.Used())
	}
}

type onceFailRuntime struct {
	*fake.Runtime
	fails atomic.Int32
}

func (r *onceFailRuntime) Create(ctx context.Context, spec types.VMSpec) (runtime.Machine, error) {
	m, err := r.Runtime.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &onceFailMachine{Machine: m, rt: r}, nil
}

type onceFailMachine struct {
	runtime.Machine
	rt *onceFailRuntime
}

func (m *onceFailMachine) Start(ctx context.Context) error {
	if m.rt.fails.Add(1) == 1 {
		return errors.New("temporary vz")
	}
	return m.Machine.Start(ctx)
}

func TestVMStartRetryClearsDisruptionTarget(t *testing.T) {
	rt := &onceFailRuntime{Runtime: fake.New()}
	e := sidecarEngine(t, rt, sidecar.None{})
	if err := e.Create(context.Background(), samplePod("boot", "uid-boot-retry"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	saw := false
	for time.Now().Before(deadline) {
		p, err := e.Get("default", "boot")
		if err != nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if p.Status.Phase == corev1.PodRunning {
			break
		}
		if c, ok := disruptionCond(p); ok && c.Status == corev1.ConditionTrue && c.Reason == ReasonDisruptionVMStartFailed {
			saw = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !saw {
		t.Fatal("DisruptionTarget was not visible while VM start backed off")
	}
	p := waitPhase(t, e, "default", "boot", corev1.PodRunning)
	if _, ok := disruptionCond(p); ok {
		t.Fatal("DisruptionTarget stayed after the VM started")
	}
}

type holdStopRuntime struct {
	*fake.Runtime
	entered chan struct{}
	hold    chan struct{}
	once    sync.Once
}

func (r *holdStopRuntime) Create(ctx context.Context, spec types.VMSpec) (runtime.Machine, error) {
	m, err := r.Runtime.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &holdStopMachine{Machine: m, rt: r}, nil
}

type holdStopMachine struct {
	runtime.Machine
	rt *holdStopRuntime
}

func (m *holdStopMachine) Stop(ctx context.Context, grace time.Duration) error {
	m.rt.once.Do(func() { close(m.rt.entered) })
	select {
	case <-m.rt.hold:
	case <-ctx.Done():
		return ctx.Err()
	}
	return m.Machine.Stop(ctx, grace)
}

func TestHostShutdownLeavesTerminalPodsUntouched(t *testing.T) {
	e := sidecarEngine(t, fake.New(), sidecar.None{})
	e.mu.Lock()
	e.pods["default/done"] = &podRecord{
		pod:     samplePod("done", "uid-done"),
		phase:   corev1.PodFailed,
		reason:  "Error",
		message: "workload exited 1",
	}
	e.pods["default/run"] = &podRecord{
		pod:   samplePod("run", "uid-run"),
		phase: corev1.PodRunning,
	}
	e.mu.Unlock()
	e.stampHostShutdown()

	done, err := e.Get("default", "done")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := disruptionCond(done); ok {
		t.Fatal("a pod that already failed was marked DisruptionTarget")
	}
	run, err := e.Get("default", "run")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := disruptionCond(run)
	if !ok || c.Status != corev1.ConditionTrue || c.Reason != ReasonDisruptionHostShutdown {
		t.Fatalf("running pod disruption %+v", c)
	}
}

func TestDrainSetsDisruptionTargetBeforeStop(t *testing.T) {
	rt := &holdStopRuntime{
		Runtime: fake.New(),
		entered: make(chan struct{}),
		hold:    make(chan struct{}),
	}
	e := sidecarEngine(t, rt, sidecar.None{})
	if err := e.Create(context.Background(), samplePod("job", "uid-drain"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "job", corev1.PodRunning)
	errCh := make(chan error, 1)
	go func() { errCh <- e.Drain(context.Background()) }()
	select {
	case <-rt.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not stop the VM")
	}
	p, err := e.Get("default", "job")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := disruptionCond(p)
	if !ok || c.Status != corev1.ConditionTrue || c.Reason != ReasonDisruptionHostShutdown {
		t.Fatalf("disruption %+v phase %s", c, p.Status.Phase)
	}
	close(rt.hold)
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not return")
	}
}
