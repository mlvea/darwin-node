package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/image"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func setCeiling(t *testing.T, d time.Duration) {
	t.Helper()
	prev := config.MaxActiveDeadline()
	config.SetMaxActiveDeadline(d)
	t.Cleanup(func() { config.SetMaxActiveDeadline(prev) })
}

type deadlineEvent struct {
	kind    string
	reason  string
	message string
	slots   int
}

// deadlineLog records events and the slot count at the moment of each one.
type deadlineLog struct {
	mu    sync.Mutex
	slots func() int
	ev    []deadlineEvent
}

func (l *deadlineLog) Normal(_ context.Context, reason, message string) {
	l.add("Normal", reason, message)
}

func (l *deadlineLog) Warn(_ context.Context, reason, message string) {
	l.add("Warning", reason, message)
}

func (l *deadlineLog) add(kind, reason, message string) {
	slots := -1
	if l.slots != nil {
		slots = l.slots()
	}
	l.mu.Lock()
	l.ev = append(l.ev, deadlineEvent{kind: kind, reason: reason, message: message, slots: slots})
	l.mu.Unlock()
}

func (l *deadlineLog) find(reason string) (deadlineEvent, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range l.ev {
		if ev.reason == reason {
			return ev, true
		}
	}
	return deadlineEvent{}, false
}

func newDeadlineEngine(t *testing.T, ceiling time.Duration) (*Engine, *fake.Runtime, *VirtualClock, *capacity.Slots, *deadlineLog) {
	t.Helper()
	setCeiling(t, ceiling)
	leakcheck.Check(t)
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = "fake"
	cfg.CacheDir = t.TempDir()
	cfg.AgentReadyTimeout = 2 * time.Second
	cfg.AllowNATWorkloads = true
	cfg.ProbeInterval = time.Hour
	rt := fake.New()
	log := &deadlineLog{slots: slots.Used}
	e := New(cfg, slots, rt, sidecar.None{}, log, "10.0.0.1")
	t.Cleanup(func() { _ = e.Close() })
	clk := NewVirtualClock(time.Unix(1_700_000_000, 0).UTC())
	e.SetVirtualClockForTest(clk)
	return e, rt, clk, slots, log
}

func waitDeadline(t *testing.T, e *Engine, name string, slots *capacity.Slots, running func() int) *corev1.Pod {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	var last *corev1.Pod
	for time.Now().Before(deadline) {
		p, err := e.Get("default", name)
		if err == nil {
			last = p
			run := 0
			if running != nil {
				run = running()
			}
			if p.Status.Phase == corev1.PodFailed && p.Status.Reason == ReasonDeadlineExceeded && slots.Used() == 0 && run == 0 {
				if p.Status.Message != ActiveDeadlineMessage {
					t.Fatalf("message %q, want %q", p.Status.Message, ActiveDeadlineMessage)
				}
				return p
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	phase, reason, msg := corev1.PodPhase(""), "", ""
	if last != nil {
		phase, reason, msg = last.Status.Phase, last.Status.Reason, last.Status.Message
	}
	run := 0
	if running != nil {
		run = running()
	}
	t.Fatalf("pod %s reason %q msg %q slots=%d running=%d after the deadline; activeDeadlineSeconds is not enforced (a wedged VM keeps the slot)",
		phase, reason, msg, slots.Used(), run)
	return nil
}

func TestEffectiveActiveDeadline(t *testing.T) {
	ceil := 90 * time.Minute
	huge := int64(24 * time.Hour / time.Second)
	exact := int64(ceil / time.Second)
	shorter := int64(30)
	zero := int64(0)
	neg := int64(-5)
	overflow := int64(mathMaxDeadlineSeconds() + 1)

	cases := []struct {
		name     string
		spec     *int64
		ceiling  time.Duration
		want     time.Duration
		effect   DeadlineEffect
		enforced bool
	}{
		{name: "unset", ceiling: ceil, want: ceil, effect: DeadlineDefaulted, enforced: true},
		{name: "huge", spec: &huge, ceiling: ceil, want: ceil, effect: DeadlineClamped, enforced: true},
		{name: "exact", spec: &exact, ceiling: ceil, want: ceil, effect: DeadlineUnchanged, enforced: true},
		{name: "shorter", spec: &shorter, ceiling: ceil, want: 30 * time.Second, effect: DeadlineUnchanged, enforced: true},
		{name: "zero spec", spec: &zero, ceiling: ceil, want: 0, effect: DeadlineUnchanged, enforced: true},
		{name: "negative spec", spec: &neg, ceiling: ceil, want: 0, effect: DeadlineUnchanged, enforced: true},
		{name: "ceiling off unset", ceiling: 0, enforced: false},
		{name: "ceiling off spec", spec: &shorter, ceiling: 0, want: 30 * time.Second, effect: DeadlineUnchanged, enforced: true},
		{name: "ceiling off overflow", spec: &overflow, ceiling: 0, enforced: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, effect, ok := EffectiveActiveDeadline(tc.spec, tc.ceiling)
			if ok != tc.enforced || effect != tc.effect || got != tc.want {
				t.Fatalf("got %s effect %d enforced %v, want %s effect %d enforced %v", got, effect, ok, tc.want, tc.effect, tc.enforced)
			}
		})
	}
}

func mathMaxDeadlineSeconds() int64 {
	return maxDeadlineSeconds
}

// TestRunawayPodKeepsVMSlotPastNinetyMinutes is the gap: the real kubelet
// kills a pod at spec.activeDeadlineSeconds, counted from status.startTime.
// A virtual-kubelet provider has to do that itself. With no deadline, or
// with one far past the 90 minute ceiling, a wedged VM keeps its slot
// after the virtual clock moves 90 minutes.
func TestRunawayPodKeepsVMSlotPastNinetyMinutes(t *testing.T) {
	huge := int64(24 * time.Hour / time.Second)
	cases := []struct {
		name     string
		deadline *int64
		reason   string
		kind     string
	}{
		{name: "unset", deadline: nil, reason: ReasonActiveDeadlineDefaulted, kind: "Normal"},
		{name: "huge", deadline: &huge, reason: ReasonActiveDeadlineClamped, kind: "Warning"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, rt, clk, slots, log := newDeadlineEngine(t, 90*time.Minute)
			pod := samplePod("wedge-"+tc.name, "uid-wedge-"+tc.name)
			pod.Spec.ActiveDeadlineSeconds = tc.deadline
			var specBefore *int64
			if tc.deadline != nil {
				n := *tc.deadline
				specBefore = &n
			}
			if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
				t.Fatal(err)
			}
			if tc.deadline == nil {
				if pod.Spec.ActiveDeadlineSeconds != nil {
					t.Fatalf("spec mutated to %d", *pod.Spec.ActiveDeadlineSeconds)
				}
			} else if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != *specBefore {
				t.Fatalf("spec mutated: %+v", pod.Spec.ActiveDeadlineSeconds)
			}
			ev, ok := log.find(tc.reason)
			if !ok || ev.kind != tc.kind {
				t.Fatalf("admission event %+v, want %s %s", ev, tc.kind, tc.reason)
			}
			if ev.slots != 0 {
				t.Fatalf("admission event while slots=%d; the ceiling must be announced before a slot is taken", ev.slots)
			}
			waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
			if slots.Used() != 1 || rt.Running() != 1 {
				t.Fatalf("before the deadline: slots=%d running=%d, want the VM held", slots.Used(), rt.Running())
			}
			if p, err := e.Get("default", pod.Name); err != nil || p.Status.StartTime == nil || !p.Status.StartTime.Time.Equal(time.Unix(1_700_000_000, 0).UTC()) {
				t.Fatalf("startTime %+v, want the virtual acceptance time", p.Status.StartTime)
			}

			clk.Advance(90*time.Minute - time.Nanosecond)
			if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase != corev1.PodRunning || slots.Used() != 1 {
				phase := corev1.PodPhase("")
				if p != nil {
					phase = p.Status.Phase
				}
				t.Fatalf("died %s before 90m (slots=%d): %v", phase, slots.Used(), err)
			}

			clk.Advance(time.Nanosecond)
			got := waitDeadline(t, e, pod.Name, slots, rt.Running)
			if _, ok := log.find(ReasonDeadlineExceeded); !ok {
				t.Fatal("missing DeadlineExceeded warning")
			}
			if got.Status.StartTime == nil || !got.Status.StartTime.Time.Equal(time.Unix(1_700_000_000, 0).UTC()) {
				t.Fatalf("startTime moved to %+v", got.Status.StartTime)
			}
		})
	}
}

func TestActiveDeadlineHonorsShorterSpec(t *testing.T) {
	e, rt, clk, slots, log := newDeadlineEngine(t, 90*time.Minute)
	secs := int64(30)
	pod := samplePod("short", "uid-short")
	pod.Spec.ActiveDeadlineSeconds = &secs
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
	if _, ok := log.find(ReasonActiveDeadlineDefaulted); ok {
		t.Fatal("a shorter spec was defaulted")
	}
	if _, ok := log.find(ReasonActiveDeadlineClamped); ok {
		t.Fatal("a shorter spec was clamped")
	}
	clk.Advance(30*time.Second - time.Nanosecond)
	if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase != corev1.PodRunning || slots.Used() != 1 {
		t.Fatalf("died before the spec deadline: %+v %v", p.Status, err)
	}
	clk.Advance(time.Nanosecond)
	waitDeadline(t, e, pod.Name, slots, rt.Running)
}

func TestActiveDeadlineZeroSpecExpiresBeforeBoot(t *testing.T) {
	e, rt, _, slots, _ := newDeadlineEngine(t, 90*time.Minute)
	secs := int64(0)
	pod := samplePod("now", "uid-now")
	pod.Spec.ActiveDeadlineSeconds = &secs
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitDeadline(t, e, pod.Name, slots, rt.Running)
	if rt.Starts() != 0 {
		t.Fatalf("starts=%d, a zero deadline booted a VM", rt.Starts())
	}
}

func TestActiveDeadlineCeilingZeroLeavesUnsetPod(t *testing.T) {
	e, rt, clk, slots, log := newDeadlineEngine(t, 0)
	pod := samplePod("open", "uid-open")
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
	if _, ok := log.find(ReasonActiveDeadlineDefaulted); ok {
		t.Fatal("ceiling 0 defaulted a deadline")
	}
	clk.Advance(3 * time.Hour)
	p, err := e.Get("default", pod.Name)
	if err != nil || p.Status.Phase != corev1.PodRunning || slots.Used() != 1 || rt.Running() != 1 {
		phase := corev1.PodPhase("")
		if p != nil {
			phase = p.Status.Phase
		}
		t.Fatalf("ceiling 0 stopped the pod: phase %s slots=%d running=%d err=%v", phase, slots.Used(), rt.Running(), err)
	}
	secs := int64(30)
	limited := samplePod("capped", "uid-capped")
	limited.Spec.ActiveDeadlineSeconds = &secs
	if err := e.Create(context.Background(), limited, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", limited.Name, corev1.PodRunning)
	clk.Advance(30*time.Second - time.Nanosecond)
	if p, err := e.Get("default", limited.Name); err != nil || p.Status.Phase != corev1.PodRunning {
		t.Fatalf("spec deadline fired early: %+v %v", p.Status, err)
	}
	clk.Advance(time.Nanosecond)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		p, err := e.Get("default", limited.Name)
		open, oerr := e.Get("default", "open")
		if err == nil && oerr == nil &&
			p.Status.Phase == corev1.PodFailed && p.Status.Reason == ReasonDeadlineExceeded &&
			open.Status.Phase == corev1.PodRunning && slots.Used() == 1 && rt.Running() == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("ceiling 0 did not keep the unset pod while the spec deadline stopped the other")
}

func TestActiveDeadlineManualClock(t *testing.T) {
	setCeiling(t, 90*time.Minute)
	rt := fake.New()
	e, clk := clockedEngine(t, rt, event.Nop{})
	e.cfg.ProbeInterval = time.Hour
	secs := int64(30)
	pod := samplePod("manual", "uid-manual")
	pod.Spec.ActiveDeadlineSeconds = &secs
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
	if !clk.WaitArmed(2 * time.Second) {
		t.Fatal("watch did not arm")
	}
	clk.Advance(30*time.Second - time.Millisecond)
	if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase != corev1.PodRunning || e.slots.Used() != 1 {
		t.Fatalf("manual clock killed the pod early: %+v", p.Status)
	}
	clk.Advance(time.Millisecond)
	waitDeadline(t, e, pod.Name, e.slots, rt.Running)
}

func TestActiveDeadlineWallClock(t *testing.T) {
	setCeiling(t, 20*time.Millisecond)
	leakcheck.Check(t)
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = "fake"
	cfg.CacheDir = t.TempDir()
	cfg.AgentReadyTimeout = 2 * time.Second
	cfg.AllowNATWorkloads = true
	cfg.ProbeInterval = time.Hour
	rt := fake.New()
	e := New(cfg, slots, rt, sidecar.None{}, event.Nop{}, "10.0.0.1")
	t.Cleanup(func() { _ = e.Close() })
	pod := samplePod("wall", "uid-wall")
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitDeadline(t, e, pod.Name, slots, rt.Running)
}

type blockingPuller struct {
	started  chan struct{}
	once     sync.Once
	canceled atomic.Bool
}

func (p *blockingPuller) Pull(ctx context.Context, _ string, _ image.RegistryCreds, _ bool) (image.LocalImage, error) {
	p.once.Do(func() { close(p.started) })
	<-ctx.Done()
	p.canceled.Store(true)
	return image.LocalImage{}, ctx.Err()
}

func TestActiveDeadlineDuringPullDoesNotTakeSlot(t *testing.T) {
	e, rt, clk, slots, _ := newDeadlineEngine(t, 90*time.Minute)
	named := vzNamed{Runtime: rt}
	e.rt = named
	puller := &blockingPuller{started: make(chan struct{})}
	e.puller = puller
	pod := samplePod("pull", "uid-pull")
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-puller.started:
	case <-time.After(2 * time.Second):
		t.Fatal("pull did not start")
	}
	if slots.Used() != 0 || rt.Starts() != 0 || rt.Running() != 0 {
		t.Fatalf("pull held slots=%d starts=%d running=%d", slots.Used(), rt.Starts(), rt.Running())
	}
	clk.Advance(90*time.Minute - time.Nanosecond)
	if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase == corev1.PodFailed || slots.Used() != 0 {
		t.Fatalf("pull died before 90m: %+v slots=%d", p.Status, slots.Used())
	}
	clk.Advance(time.Nanosecond)
	waitDeadline(t, e, pod.Name, slots, rt.Running)
	if !puller.canceled.Load() {
		t.Fatal("deadline did not cancel the pull")
	}
	if rt.Starts() != 0 {
		t.Fatalf("starts=%d, a pull-phase deadline booted a VM", rt.Starts())
	}
}

func TestDeleteDuringPullIsNotDeadlineExceeded(t *testing.T) {
	e, rt, _, slots, log := newDeadlineEngine(t, 90*time.Minute)
	e.rt = vzNamed{Runtime: rt}
	puller := &blockingPuller{started: make(chan struct{})}
	e.puller = puller
	pod := samplePod("drop", "uid-drop")
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-puller.started:
	case <-time.After(2 * time.Second):
		t.Fatal("pull did not start")
	}
	if slots.Used() != 0 || rt.Starts() != 0 {
		t.Fatalf("pull took a slot: used=%d starts=%d", slots.Used(), rt.Starts())
	}
	if err := e.Delete(context.Background(), "default", pod.Name, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Get("default", pod.Name); err == nil {
		t.Fatal("deleted pod is still present")
	}
	if slots.Used() != 0 || rt.Starts() != 0 || rt.Running() != 0 {
		t.Fatalf("after delete slots=%d starts=%d running=%d", slots.Used(), rt.Starts(), rt.Running())
	}
	if !puller.canceled.Load() {
		t.Fatal("delete did not cancel the pull")
	}
	if _, ok := log.find(ReasonDeadlineExceeded); ok {
		t.Fatal("a pull cancelled by Delete was reported as DeadlineExceeded")
	}
}

func TestActiveDeadlineRecomputedAfterRestart(t *testing.T) {
	setCeiling(t, 90*time.Minute)
	cache := t.TempDir()
	const uid = "uid-deadline-restart"
	plantPodDir(t, cache, uid)
	rt := fake.New()
	e := restartEngine(t, cache, rt)
	origin := time.Unix(1_700_000_000, 0).UTC()
	clk := NewVirtualClock(origin.Add(89 * time.Minute))
	e.SetVirtualClockForTest(clk)
	pod := samplePod("web", uid)
	pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
	st := metav1.NewTime(origin)
	pod.Status = runningStatus(0)
	pod.Status.StartTime = &st
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", pod.Name, corev1.PodRunning)
	if p.Status.StartTime == nil || !p.Status.StartTime.Time.Equal(origin) {
		t.Fatalf("startTime reset to %+v", p.Status.StartTime)
	}
	if e.slots.Used() != 1 || rt.Running() != 1 {
		t.Fatalf("restart did not hold the VM: slots=%d running=%d", e.slots.Used(), rt.Running())
	}
	clk.Advance(time.Minute - time.Nanosecond)
	if p, err := e.Get("default", pod.Name); err != nil || p.Status.Phase != corev1.PodRunning {
		t.Fatalf("died before the remaining minute: %+v", p.Status)
	}
	clk.Advance(time.Nanosecond)
	got := waitDeadline(t, e, pod.Name, e.slots, rt.Running)
	if got.Status.StartTime == nil || !got.Status.StartTime.Time.Equal(origin) {
		t.Fatalf("startTime after expiry %+v, want %s", got.Status.StartTime, origin)
	}
}

func TestActiveDeadlineAlreadyExpiredDoesNotBoot(t *testing.T) {
	setCeiling(t, 90*time.Minute)
	cache := t.TempDir()
	const uid = "uid-deadline-expired"
	plantPodDir(t, cache, uid)
	rt := fake.New()
	e := restartEngine(t, cache, rt)
	origin := time.Unix(1_700_000_000, 0).UTC()
	clk := NewVirtualClock(origin.Add(91 * time.Minute))
	e.SetVirtualClockForTest(clk)
	pod := samplePod("old", uid)
	pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
	st := metav1.NewTime(origin)
	pod.Status = runningStatus(0)
	pod.Status.StartTime = &st
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	got := waitDeadline(t, e, pod.Name, e.slots, rt.Running)
	if rt.Starts() != 0 {
		t.Fatalf("starts=%d, an expired pod booted", rt.Starts())
	}
	if got.Status.StartTime == nil || !got.Status.StartTime.Time.Equal(origin) {
		t.Fatalf("startTime %+v", got.Status.StartTime)
	}
}

func TestActiveDeadlineSurvivesSupervisorAdopt(t *testing.T) {
	leakcheck.Check(t)
	setCeiling(t, 0)
	dir := shortRunDir(t)
	sup := startSup(t, dir, 0, true)
	cache := t.TempDir()
	e1, _ := supEngine(t, cache, dir, false)
	pod := supPod("live", "uid-live")
	if err := e1.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	running := waitSupRunning(t, e1, "live")
	if running.Status.StartTime == nil {
		t.Fatal("missing startTime")
	}
	origin := running.Status.StartTime.Time
	crashEngine(t, e1)

	setCeiling(t, 90*time.Minute)
	e2, supRT := supEngine(t, cache, dir, false)
	t.Cleanup(func() { _ = e2.Close() })
	clk := NewVirtualClock(origin.Add(89 * time.Minute))
	e2.SetVirtualClockForTest(clk)
	again := replaySupPod("live", "uid-live")
	st := metav1.NewTime(origin)
	again.Status.StartTime = &st
	if err := e2.Create(context.Background(), again, Credentials{}); err != nil {
		t.Fatal(err)
	}
	got := waitSupRunning(t, e2, "live")
	if got.Status.StartTime == nil || !got.Status.StartTime.Time.Equal(origin) {
		t.Fatalf("adopt reset startTime to %+v, want %s", got.Status.StartTime, origin)
	}
	if sup.rt.Starts() != 1 || sup.rt.Running() != 1 || e2.slots.Used() != 1 {
		t.Fatalf("adopt booted a new VM: starts=%d running=%d slots=%d", sup.rt.Starts(), sup.rt.Running(), e2.slots.Used())
	}
	clk.Advance(time.Minute - time.Nanosecond)
	if p, err := e2.Get("default", "live"); err != nil || p.Status.Phase != corev1.PodRunning {
		t.Fatalf("died before the remaining minute: %+v", p.Status)
	}
	clk.Advance(time.Nanosecond)
	done := waitDeadline(t, e2, "live", e2.slots, sup.rt.Running)
	if done.Status.StartTime == nil || !done.Status.StartTime.Time.Equal(origin) {
		t.Fatalf("startTime after adopt expiry %+v", done.Status.StartTime)
	}
	if supRT.HeldSlots() != 0 {
		t.Fatalf("supervisor still holds %d", supRT.HeldSlots())
	}
}

func TestActiveDeadlineExpiredAdoptStopsVM(t *testing.T) {
	leakcheck.Check(t)
	setCeiling(t, 0)
	dir := shortRunDir(t)
	sup := startSup(t, dir, 0, true)
	cache := t.TempDir()
	e1, _ := supEngine(t, cache, dir, false)
	if err := e1.Create(context.Background(), supPod("old", "uid-old"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	running := waitSupRunning(t, e1, "old")
	origin := running.Status.StartTime.Time
	crashEngine(t, e1)

	setCeiling(t, 90*time.Minute)
	e2, _ := supEngine(t, cache, dir, false)
	t.Cleanup(func() { _ = e2.Close() })
	e2.SetVirtualClockForTest(NewVirtualClock(origin.Add(91 * time.Minute)))
	again := replaySupPod("old", "uid-old")
	st := metav1.NewTime(origin)
	again.Status.StartTime = &st
	if err := e2.Create(context.Background(), again, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitDeadline(t, e2, "old", e2.slots, sup.rt.Running)
	if sup.rt.Starts() != 1 {
		t.Fatalf("starts=%d, expiry booted another VM", sup.rt.Starts())
	}
}
