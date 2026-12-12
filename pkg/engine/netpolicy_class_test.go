package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/supervisor"

	corev1 "k8s.io/api/core/v1"
)

// TestUserspaceNetPolicyRejectionFailsThePod is BH-1: a supervisor that
// refuses the snapshot (here, SimVZ has no userspace gateway, so
// ApplyNetPolicy fails) must fail the pod once. The start is not retried,
// the slot is released, and no VM is left running.
func TestUserspaceNetPolicyRejectionFailsThePod(t *testing.T) {
	leakcheck.Check(t)
	dir := shortRunDir(t)
	sim := simvz.New(simvz.Options{Dir: t.TempDir()})
	ctx, cancel := context.WithCancel(context.Background())
	srv := &supervisor.Server{
		Slot:          0,
		RunDir:        dir,
		RT:            sim,
		BinaryVersion: "sv-sim",
		Deadman:       time.Hour,
	}
	done := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = srv.Serve(ctx)
		close(done)
	}()
	path := supervisor.SocketPath(dir, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		select {
		case <-done:
			t.Fatalf("supervisor exited: %v", serveErr)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("supervisor did not exit: %v", serveErr)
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
		VMRuntime:        simvz.Name,
		BinaryVersion:    "sv-sim",
		UserspaceNetwork: true,
		Dial: func(ctx context.Context, slot int) (*supervisor.Client, error) {
			return supervisor.Dial(ctx, supervisor.SocketPath(dir, slot), "sv-sim", slot)
		},
	})
	e := New(cfg, slots, inner, sidecar.None{}, rec, "10.0.0.1")
	t.Cleanup(func() { _ = e.Close() })
	snap := rejectSnap("uid-reject", "reject")
	if err := e.NetPolicyPublisher().Publish(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(context.Background(), supPod("reject", "uid-reject"), Credentials{}); err != nil {
		t.Fatal(err)
	}

	var got *corev1.Pod
	waitUntil := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitUntil) {
		p, err := e.Get("default", "reject")
		if err == nil {
			got = p
			if p.Status.Phase == corev1.PodFailed && p.Status.Reason == ReasonUserspaceNetPolicyRejected {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got == nil || got.Status.Phase != corev1.PodFailed || got.Status.Reason != ReasonUserspaceNetPolicyRejected {
		phase, reason, msg := "", "", ""
		if got != nil {
			phase, reason, msg = string(got.Status.Phase), got.Status.Reason, got.Status.Message
		}
		t.Fatalf("phase %s reason %q message %q events %v", phase, reason, msg, rec.lines())
	}
	if !strings.Contains(strings.ToLower(got.Status.Message), "netpolicy") && !strings.Contains(strings.ToLower(got.Status.Message), "gateway") {
		t.Fatalf("message %q", got.Status.Message)
	}
	if !rec.has(ReasonUserspaceNetPolicyRejected) {
		t.Fatalf("events %v", rec.lines())
	}
	if rec.has(event.ReasonBackOff) {
		t.Fatalf("supervisor rejection was retried: %v", rec.lines())
	}
	if sim.Running() != 0 {
		t.Fatalf("simvz running %d", sim.Running())
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slots still held: %d", e.slots.Used())
	}
}

func rejectSnap(uid, name string) netpolicy.Snapshot {
	snap := netpolicy.Snapshot{
		Version:     netpolicy.SchemaVersion,
		Generation:  1,
		Pod:         netpolicy.PodRef{Namespace: "default", Name: name, UID: uid},
		Egress:      netpolicy.EgressAllow{Mode: netpolicy.EgressAllowPublic, Rules: []netpolicy.AllowRule{}},
		ClusterDNS:  netpolicy.DNSRecords{},
		ServiceVIPs: netpolicy.ServiceVIPMap{},
		DeniedCIDRs: netpolicy.DefaultDeniedCIDRs(),
	}
	snap.SumHash()
	return snap
}
