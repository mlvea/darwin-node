package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
)

// A hybrid sidecar that exits under RestartPolicy Always, or under OnFailure
// with a non-zero status, has to be started again. Until it is, the pod stays
// Running and not Ready and holds one of the two VM slots. The VM itself stays
// up: this is a container restart, not a second machine. OnFailure with exit 0
// is a completed container and is not restarted. A restart that cannot start
// the container fails the pod and releases the slot.

type restartingSidecar struct {
	sidecar.None
	mu          sync.Mutex
	boxes       map[string]*restartBox
	exitOnFirst map[string]int
	exitAlways  map[string]int
	failOn      map[string]int
}

type restartBox struct {
	creates int
	state   string
	code    int
	id      string
	started time.Time
}

func newRestartingSidecar() *restartingSidecar {
	return &restartingSidecar{
		boxes:       map[string]*restartBox{},
		exitOnFirst: map[string]int{},
		exitAlways:  map[string]int{},
		failOn:      map[string]int{},
	}
}

func (s *restartingSidecar) box(name string) *restartBox {
	b := s.boxes[name]
	if b == nil {
		b = &restartBox{}
		s.boxes[name] = b
	}
	return b
}

func (s *restartingSidecar) Create(_ context.Context, _ *corev1.Pod, c corev1.Container, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.box(c.Name)
	b.creates++
	if n := s.failOn[c.Name]; n > 0 && b.creates == n {
		return fmt.Errorf("docker start %s failed", c.Name)
	}
	b.id = fmt.Sprintf("mem://%s-%d", c.Name, b.creates)
	b.started = time.Now()
	if code, ok := s.exitOnFirst[c.Name]; ok && b.creates == 1 {
		b.state = "terminated"
		b.code = code
		return nil
	}
	if code, ok := s.exitAlways[c.Name]; ok {
		b.state = "terminated"
		b.code = code
		return nil
	}
	b.state = "running"
	b.code = 0
	return nil
}

func (s *restartingSidecar) List(context.Context, string, string) ([]sidecar.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.boxes) == 0 {
		return nil, nil
	}
	out := make([]sidecar.Status, 0, len(s.boxes))
	for name, b := range s.boxes {
		if b.state == "" {
			continue
		}
		out = append(out, sidecar.Status{
			Name:       name,
			ID:         b.id,
			State:      b.state,
			ExitCode:   b.code,
			StartedAt:  b.started,
			FinishedAt: b.started,
		})
	}
	return out, nil
}

func (s *restartingSidecar) kill(name string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.box(name)
	b.state = "terminated"
	b.code = code
}

func (s *restartingSidecar) createsOf(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[name]
	if b == nil {
		return 0
	}
	return b.creates
}

func TestHybridSidecarRestartsWhenPolicySaysSo(t *testing.T) {
	cases := []struct {
		name   string
		policy corev1.RestartPolicy
		code   int
	}{
		{name: "always-nonzero", policy: corev1.RestartPolicyAlways, code: 1},
		{name: "always-zero", policy: corev1.RestartPolicyAlways, code: 0},
		{name: "on-failure", policy: corev1.RestartPolicyOnFailure, code: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := fake.New()
			sc := newRestartingSidecar()
			e := sidecarEngine(t, rt, sc)
			if err := e.Create(context.Background(), hybridPod("hy", "uid-hy-"+tc.name, tc.policy), Credentials{}); err != nil {
				t.Fatal(err)
			}
			waitRunningReady(t, e, "hy", nil)
			if sc.createsOf("log") != 1 {
				t.Fatalf("creates before exit = %d", sc.createsOf("log"))
			}
			sc.kill("log", tc.code)
			p := waitPhase(t, e, "default", "hy", corev1.PodFailed)
			if sc.createsOf("log") != 1 {
				t.Fatalf("creates=%d, the sidecar was started again", sc.createsOf("log"))
			}
			if !strings.Contains(p.Status.Message, "in-place restart") {
				t.Fatalf("message %q", p.Status.Message)
			}
			waitVMReaped(t, e, rt, "hy", "uid-hy-"+tc.name)
		})
	}
}

func TestHybridSidecarExitedBeforeReadyIsRestarted(t *testing.T) {
	rt := fake.New()
	sc := newRestartingSidecar()
	sc.exitOnFirst["log"] = 9
	e := sidecarEngine(t, rt, sc)
	if err := e.Create(context.Background(), hybridPod("hy", "uid-hy", corev1.RestartPolicyAlways), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "hy", corev1.PodFailed)
	if sc.createsOf("log") != 1 {
		t.Fatalf("creates=%d", sc.createsOf("log"))
	}
	if !strings.Contains(p.Status.Message, "in-place restart") {
		t.Fatalf("message %q", p.Status.Message)
	}
	waitVMReaped(t, e, rt, "hy", "uid-hy")
}

func TestHybridSidecarRestartLeavesSiblingRunning(t *testing.T) {
	rt := fake.New()
	sc := newRestartingSidecar()
	e := sidecarEngine(t, rt, sc)
	pod := hybridPod("hy", "uid-hy", corev1.RestartPolicyAlways)
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "metrics", Image: "busybox"})
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitRunningReady(t, e, "hy", nil)
	sc.kill("log", 1)
	p := waitPhase(t, e, "default", "hy", corev1.PodFailed)
	if sc.createsOf("log") != 1 || sc.createsOf("metrics") != 1 {
		t.Fatalf("log creates=%d metrics creates=%d", sc.createsOf("log"), sc.createsOf("metrics"))
	}
	if !strings.Contains(p.Status.Message, "in-place restart") {
		t.Fatalf("message %q", p.Status.Message)
	}
	waitVMReaped(t, e, rt, "hy", "uid-hy")
}

func TestHybridSidecarOnFailureZeroDoesNotRestart(t *testing.T) {
	rt := fake.New()
	sc := newRestartingSidecar()
	e := sidecarEngine(t, rt, sc)
	if err := e.Create(context.Background(), hybridPod("hy", "uid-hy", corev1.RestartPolicyOnFailure), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitRunningReady(t, e, "hy", nil)
	sc.kill("log", 0)
	deadline := time.Now().Add(5 * time.Second)
	observed := false
	for time.Now().Before(deadline) {
		if sc.createsOf("log") != 1 {
			t.Fatalf("OnFailure exit 0 restarted the sidecar (%d creates)", sc.createsOf("log"))
		}
		p, err := e.Get("default", "hy")
		if err == nil && p.Status.Phase == corev1.PodFailed {
			t.Fatalf("OnFailure exit 0 failed the pod: %s", p.Status.Message)
		}
		if err == nil && p.Status.Phase == corev1.PodRunning && !podReady(p) {
			observed = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !observed {
		t.Fatal("OnFailure exit 0 did not clear PodReady")
	}
	hold := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(hold) {
		if n := sc.createsOf("log"); n != 1 {
			t.Fatalf("OnFailure exit 0 restarted the sidecar (%d creates)", n)
		}
		p, err := e.Get("default", "hy")
		if err != nil {
			t.Fatal(err)
		}
		if p.Status.Phase != corev1.PodRunning || podReady(p) {
			t.Fatalf("phase %s ready %v, completed sidecar must stay down", p.Status.Phase, podReady(p))
		}
		time.Sleep(15 * time.Millisecond)
	}
	p, err := e.Get("default", "hy")
	if err != nil {
		t.Fatal(err)
	}
	side := containerStatus(p, "log")
	if side == nil || side.RestartCount != 0 || side.State.Terminated == nil || side.State.Terminated.ExitCode != 0 {
		t.Fatalf("sidecar %+v", side)
	}
	if e.slots.Used() != 1 || rt.Running() != 1 {
		t.Fatalf("slots=%d running=%d, completed sidecar must keep the VM", e.slots.Used(), rt.Running())
	}
}

func TestHybridSidecarRestartFailureReleasesSlot(t *testing.T) {
	rt := fake.New()
	sc := newRestartingSidecar()
	sc.failOn["log"] = 2
	e := sidecarEngine(t, rt, sc)
	if err := e.Create(context.Background(), hybridPod("hy", "uid-hy", corev1.RestartPolicyAlways), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitRunningReady(t, e, "hy", nil)
	sc.kill("log", 1)
	deadline := time.Now().Add(5 * time.Second)
	var got *corev1.Pod
	for time.Now().Before(deadline) {
		p, err := e.Get("default", "hy")
		if err == nil && p.Status.Phase == corev1.PodFailed {
			got = p
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got == nil {
		p, _ := e.Get("default", "hy")
		phase := corev1.PodPhase("missing")
		msg := ""
		if p != nil {
			phase = p.Status.Phase
			msg = p.Status.Message
		}
		t.Fatalf("restart error left the pod up: creates=%d phase=%s msg=%q running=%d slots=%d", sc.createsOf("log"), phase, msg, rt.Running(), e.slots.Used())
	}
	if !strings.Contains(got.Status.Message, "log") || !strings.Contains(got.Status.Message, "restart") {
		t.Fatalf("message %q", got.Status.Message)
	}
	waitVMReaped(t, e, rt, "hy", "uid-hy")
	if err := e.Create(context.Background(), samplePod("hy-next", "uid-hy-next"), Credentials{}); err != nil {
		t.Fatalf("slot not reusable after sidecar restart failure: %v", err)
	}
	if err := e.Create(context.Background(), samplePod("hy-cap", "uid-hy-cap"), Credentials{}); err != nil {
		t.Fatalf("second slot not free: %v", err)
	}
	waitPhase(t, e, "default", "hy-next", corev1.PodRunning)
	waitPhase(t, e, "default", "hy-cap", corev1.PodRunning)
	err := e.Create(context.Background(), samplePod("hy-over", "uid-hy-over"), Credentials{})
	if !errors.Is(err, capacity.ErrVMCapacityExhausted) {
		if err == nil {
			_ = e.Delete(context.Background(), "default", "hy-over", 0)
		}
		t.Fatalf("cap after sidecar restart failure: %v", err)
	}
}

// A sidecar that exits on every start fails the pod on the first exit.
// It is not started again, and the VM slot is released.
func TestHybridSidecarCrashLoopBacksOff(t *testing.T) {
	rt := fake.New()
	sc := newRestartingSidecar()
	sc.exitAlways["log"] = 1
	e := sidecarEngine(t, rt, sc)
	pod := hybridPod("hy", "uid-hy", corev1.RestartPolicyAlways)
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "metrics", Image: "busybox"})
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "hy", corev1.PodFailed)
	if sc.createsOf("log") != 1 || sc.createsOf("metrics") != 1 {
		t.Fatalf("log creates=%d metrics creates=%d", sc.createsOf("log"), sc.createsOf("metrics"))
	}
	if !strings.Contains(p.Status.Message, "in-place restart") {
		t.Fatalf("message %q", p.Status.Message)
	}
	waitVMReaped(t, e, rt, "hy", "uid-hy")
}

func TestSidecarRestartBackoffMatchesKubelet(t *testing.T) {
	e := sidecarEngine(t, fake.New(), sidecar.None{})
	key := "pod/log"
	now := time.Now()
	if e.sidecarBackOff.IsInBackOffSince(key, now) {
		t.Fatal("the first exit is already backing off")
	}
	e.sidecarBackOff.Next(key, now)
	if d := e.sidecarBackOff.Get(key); d != 10*time.Second {
		t.Fatalf("base delay %s, kubelet starts at 10s", d)
	}
	if !e.sidecarBackOff.IsInBackOffSince(key, now) {
		t.Fatal("10s backoff did not arm")
	}
	if e.sidecarBackOff.IsInBackOffSince(key, now.Add(-10*time.Second)) {
		t.Fatal("10s backoff was still in force 10s after the exit")
	}
	e.sidecarBackOff.Next(key, now)
	if d := e.sidecarBackOff.Get(key); d != 20*time.Second {
		t.Fatalf("second delay %s, want 20s", d)
	}
	for i := 0; i < 8; i++ {
		e.sidecarBackOff.Next(key, now)
	}
	if d := e.sidecarBackOff.Get(key); d != 300*time.Second {
		t.Fatalf("cap %s, kubelet caps at 5m", d)
	}
	// client-go resets once the exit is more than twice the cap after the last update.
	stable := now.Add(2*300*time.Second + time.Second)
	if e.sidecarBackOff.IsInBackOffSince(key, stable) {
		t.Fatal("backoff did not reset after the container stayed up")
	}
	e.sidecarBackOff.Next(key, stable)
	if d := e.sidecarBackOff.Get(key); d != 10*time.Second {
		t.Fatalf("delay after a stable stretch %s, want 10s", d)
	}
}
