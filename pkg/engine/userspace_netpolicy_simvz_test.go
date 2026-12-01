package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/supervisor"

	corev1 "k8s.io/api/core/v1"
)

type npEvents struct {
	mu    sync.Mutex
	warns []string
}

func (r *npEvents) Normal(context.Context, string, string) {}

func (r *npEvents) Warn(_ context.Context, reason, message string) {
	r.mu.Lock()
	r.warns = append(r.warns, reason+" "+message)
	r.mu.Unlock()
}

func (r *npEvents) has(reason string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, line := range r.warns {
		if strings.HasPrefix(line, reason+" ") || line == reason {
			return true
		}
	}
	return false
}

func (r *npEvents) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.warns))
	copy(out, r.warns)
	return out
}

// TestUserspaceMissingNetPolicyFailsClosedOnSimVZ starts a pod against a
// SimVZ supervisor that does not advertise netpolicy. The VM must not
// boot, and the pod must fail with UserspaceNetPolicyUnsupported rather
// than retrying the start.
func TestUserspaceMissingNetPolicyFailsClosedOnSimVZ(t *testing.T) {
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
	srv.SetCapabilities([]string{supervisor.CapHeartbeat, supervisor.CapPause})
	done := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = srv.Serve(ctx)
		close(done)
	}()
	path := supervisor.SocketPath(dir, 0)
	deadline := time.Now().Add(3 * time.Second)
	up := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			up = true
			break
		}
		select {
		case <-done:
			t.Fatalf("supervisor exited: %v", serveErr)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !up {
		cancel()
		t.Fatalf("socket %s did not appear", path)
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
	cfg.AgentReadyTimeout = 2 * time.Second
	cfg.ProbeInterval = time.Hour
	inner := supervised.New(supervised.Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        simvz.Name,
		BinaryVersion:    "sv-sim",
		UserspaceNetwork: true,
	})
	e := New(cfg, slots, inner, sidecar.None{}, rec, "10.0.0.1")
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Create(context.Background(), supPod("job", "uid-job"), Credentials{}); err != nil {
		t.Fatal(err)
	}

	var got *corev1.Pod
	waitUntil := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitUntil) {
		p, err := e.Get("default", "job")
		if err == nil {
			got = p
			if p.Status.Phase == corev1.PodFailed && p.Status.Reason == event.ReasonUserspaceNetPolicyUnsupported {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got == nil || got.Status.Phase != corev1.PodFailed || got.Status.Reason != event.ReasonUserspaceNetPolicyUnsupported {
		phase, reason, msg := "", "", ""
		if got != nil {
			phase, reason, msg = string(got.Status.Phase), got.Status.Reason, got.Status.Message
		}
		t.Fatalf("phase %s reason %q message %q events %v", phase, reason, msg, rec.lines())
	}
	if !strings.Contains(strings.ToLower(got.Status.Message), "netpolicy") {
		t.Fatalf("message %q", got.Status.Message)
	}
	if !rec.has(event.ReasonUserspaceNetPolicyUnsupported) {
		t.Fatalf("events %v", rec.lines())
	}
	if rec.has(event.ReasonBackOff) {
		t.Fatalf("missing capability was retried: %v", rec.lines())
	}
	if sim.Running() != 0 {
		t.Fatalf("simvz running %d", sim.Running())
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slots still held: %d", e.slots.Used())
	}
}
