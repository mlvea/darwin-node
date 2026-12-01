package engine

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
)

// TestUserspaceNetPolicyTransportIsRetriedAndVMStops is BH-1 for a dropped
// ctrl.sock. The VM is stopped, the start backs off, and the next attempt
// applies the snapshot. The pod is not failed as a policy rejection.
func TestUserspaceNetPolicyTransportIsRetriedAndVMStops(t *testing.T) {
	leakcheck.Check(t)
	dir := shortRunDir(t)
	frt := fake.New()
	ctx, cancel := context.WithCancel(context.Background())
	srv := &supervisor.Server{
		Slot:              0,
		RunDir:            dir,
		RT:                frt,
		BinaryVersion:     "sv-test",
		Deadman:           time.Hour,
		DropPushNetPolicy: 1,
	}
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx)
		close(done)
	}()
	path := supervisor.SocketPath(dir, 0)
	waitSock(t, path, done)
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("first supervisor did not exit")
		}
	})

	rec := &npEvents{}
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = "fake"
	cfg.CacheDir = t.TempDir()
	cfg.AllowNATWorkloads = true
	cfg.AgentReadyTimeout = 200 * time.Millisecond
	cfg.ProbeInterval = time.Hour
	inner := supervised.New(supervised.Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        types.RuntimeFake,
		BinaryVersion:    "sv-test",
		UserspaceNetwork: true,
		Dial: func(dctx context.Context, slot int) (*supervisor.Client, error) {
			return supervisor.Dial(dctx, supervisor.SocketPath(dir, slot), "sv-test", slot)
		},
	})
	e := New(cfg, slots, inner, sidecar.None{}, rec, "10.0.0.1")
	clk := newManualClock(time.Now())
	e.clock = clk
	t.Cleanup(func() { _ = e.Close() })
	if err := e.NetPolicyPublisher().Publish(context.Background(), rejectSnap("uid-transport", "transport")); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(context.Background(), supPod("transport", "uid-transport"), Credentials{}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	backed := false
	for time.Now().Before(deadline) {
		p, err := e.Get("default", "transport")
		if err == nil && p.Status.Phase == corev1.PodFailed {
			t.Fatalf("transport error failed the pod: %s %s events %v", p.Status.Reason, p.Status.Message, rec.lines())
		}
		if err == nil && p.Status.Reason == event.ReasonBackOff && e.slots.Used() == 0 && frt.Running() == 0 {
			backed = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !backed {
		p, _ := e.Get("default", "transport")
		phase, reason, msg := corev1.PodPhase(""), "", ""
		if p != nil {
			phase, reason, msg = p.Status.Phase, p.Status.Reason, p.Status.Message
		}
		t.Fatalf("start did not back off with the VM stopped: phase %s reason %q message %q running %d slots %d events %v",
			phase, reason, msg, frt.Running(), e.slots.Used(), rec.lines())
	}
	if rec.has(ReasonUserspaceNetPolicyRejected) {
		t.Fatalf("transport error was a rejection: %v", rec.lines())
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("dropped push left the supervisor running")
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	srv2 := &supervisor.Server{
		Slot:          0,
		RunDir:        dir,
		RT:            frt,
		BinaryVersion: "sv-test",
		Deadman:       time.Hour,
	}
	done2 := make(chan struct{})
	go func() {
		_ = srv2.Serve(ctx2)
		close(done2)
	}()
	t.Cleanup(func() {
		cancel2()
		select {
		case <-done2:
		case <-time.After(5 * time.Second):
			t.Error("second supervisor did not exit")
		}
	})
	waitSock(t, path, done2)
	if !clk.WaitArmed(2 * time.Second) {
		t.Fatal("backoff timer was not armed")
	}
	clk.Advance(time.Second)

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(frt.NetPolicyApplies("uid-transport")) > 0 {
			break
		}
		if clk.armed() {
			clk.Advance(2 * time.Second)
		}
		time.Sleep(10 * time.Millisecond)
	}
	applies := frt.NetPolicyApplies("uid-transport")
	if len(applies) == 0 {
		p, _ := e.Get("default", "transport")
		phase, reason, msg := corev1.PodPhase(""), "", ""
		if p != nil {
			phase, reason, msg = p.Status.Phase, p.Status.Reason, p.Status.Message
		}
		t.Fatalf("retried start did not apply the snapshot: phase %s reason %q message %q events %v", phase, reason, msg, rec.lines())
	}
	p, err := e.Get("default", "transport")
	if err != nil {
		t.Fatal(err)
	}
	if p.Status.Reason == ReasonUserspaceNetPolicyRejected || rec.has(ReasonUserspaceNetPolicyRejected) {
		t.Fatalf("retried transport error was rejected: %s %v", p.Status.Reason, rec.lines())
	}
}

func waitSock(t *testing.T, path string, done <-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-done:
			t.Fatalf("supervisor exited before %s appeared", path)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("socket %s did not appear", path)
}
