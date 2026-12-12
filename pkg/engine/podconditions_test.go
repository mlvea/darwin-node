package engine

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/image"
	"github.com/mlvea/darwin-node/pkg/imagepolicy"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type condEvents struct {
	mu    sync.Mutex
	items []string
}

func (c *condEvents) Normal(_ context.Context, reason, message string) {
	c.add("N", reason, message)
}

func (c *condEvents) Warn(_ context.Context, reason, message string) {
	c.add("W", reason, message)
}

func (c *condEvents) add(kind, reason, message string) {
	c.mu.Lock()
	c.items = append(c.items, kind+" "+reason+" "+message)
	c.mu.Unlock()
}

func (c *condEvents) count(reason string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, item := range c.items {
		if condEventReason(item) == reason {
			n++
		}
	}
	return n
}

func (c *condEvents) warnCount(reason string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	prefix := "W " + reason
	for _, item := range c.items {
		if len(item) >= len(prefix) && item[:len(prefix)] == prefix && (len(item) == len(prefix) || item[len(prefix)] == ' ') {
			n++
		}
	}
	return n
}

func condEventReason(item string) string {
	if len(item) < 2 || item[1] != ' ' {
		return ""
	}
	rest := item[2:]
	for i := 0; i < len(rest); i++ {
		if rest[i] == ' ' {
			return rest[:i]
		}
	}
	return rest
}

func findCond(p *corev1.Pod, typ corev1.PodConditionType) (corev1.PodCondition, bool) {
	if p == nil {
		return corev1.PodCondition{}, false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == typ {
			return c, true
		}
	}
	return corev1.PodCondition{}, false
}

func requireCond(t *testing.T, p *corev1.Pod, typ corev1.PodConditionType, st corev1.ConditionStatus, reason string) corev1.PodCondition {
	t.Helper()
	c, ok := findCond(p, typ)
	if !ok {
		t.Fatalf("missing condition %s in %+v", typ, p.Status.Conditions)
	}
	if c.Status != st || c.Reason != reason {
		t.Fatalf("%s status=%s reason=%q message=%q, want %s %s", typ, c.Status, c.Reason, c.Message, st, reason)
	}
	if c.LastTransitionTime.IsZero() {
		t.Fatalf("%s LastTransitionTime is zero", typ)
	}
	return c
}

func hasStandardConds(t *testing.T, p *corev1.Pod) {
	t.Helper()
	for _, typ := range []corev1.PodConditionType{corev1.PodScheduled, corev1.PodInitialized, corev1.ContainersReady, corev1.PodReady} {
		if _, ok := findCond(p, typ); !ok {
			t.Fatalf("missing standard condition %s in %+v", typ, p.Status.Conditions)
		}
	}
}

func refuseSnapshot(t *testing.T, p *corev1.Pod, ev *condEvents) {
	t.Helper()
	for _, c := range p.Status.Conditions {
		if c.Reason == reasonSnapshot {
			t.Fatalf("SnapshotRestored was published: %+v", c)
		}
	}
	if ev != nil && ev.count(reasonSnapshot) != 0 {
		t.Fatal("SnapshotRestored event was recorded")
	}
}

type countRT struct {
	*fake.Runtime
	creates atomic.Int32
}

func (c *countRT) Create(ctx context.Context, spec types.VMSpec) (runtime.Machine, error) {
	c.creates.Add(1)
	return c.Runtime.Create(ctx, spec)
}

func (c *countRT) Name() types.RuntimeName { return types.RuntimeVZ }

type gatePuller struct {
	img     image.LocalImage
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	slots   func() int
	creates func() int
	early   atomic.Bool
	calls   atomic.Int32
}

func (p *gatePuller) Pull(ctx context.Context, _ string, _ image.RegistryCreds, _ bool) (image.LocalImage, error) {
	p.calls.Add(1)
	p.once.Do(func() { close(p.entered) })
	if p.slots() != 0 || p.creates() != 0 {
		p.early.Store(true)
	}
	select {
	case <-ctx.Done():
		return image.LocalImage{}, ctx.Err()
	case <-p.release:
	}
	// Signature verify is part of a successful pull. The slot is still
	// not taken when that check returns.
	if p.slots() != 0 || p.creates() != 0 {
		p.early.Store(true)
	}
	return p.img, nil
}

func TestSlotNotHeldUntilPullAndVerifyReturn(t *testing.T) {
	inner := fake.New()
	rt := &countRT{Runtime: inner}
	ev := &condEvents{}
	e, _ := clockedEngine(t, rt, ev)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	pull := &gatePuller{
		img:     writeTinyImage(t),
		entered: make(chan struct{}),
		release: release,
		slots:   func() int { return e.slots.Used() },
		creates: func() int { return int(rt.creates.Load()) },
	}
	e.puller = pull
	if err := e.Create(context.Background(), samplePod("pull", "uid-gate"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pull.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pull did not start")
	}
	if pull.early.Load() {
		t.Fatal("slot or VM create happened before pull and verify returned")
	}
	if e.slots.Used() != 0 || rt.creates.Load() != 0 || inner.Starts() != 0 {
		t.Fatalf("during pull slots=%d creates=%d starts=%d", e.slots.Used(), rt.creates.Load(), inner.Starts())
	}
	p, err := e.Get("default", "pull")
	if err != nil {
		t.Fatal(err)
	}
	requireCond(t, p, condImageReady, corev1.ConditionFalse, reasonImagePulling)
	slot := requireCond(t, p, condVMSlotAllocated, corev1.ConditionFalse, reasonWaitingSlot)
	if slot.Message == "slot=0" || slot.Message == "slot=1" {
		t.Fatalf("waiting pod recorded a slot: %q", slot.Message)
	}
	requireCond(t, p, condVMReady, corev1.ConditionFalse, reasonColdBoot)
	imgAt := requireCond(t, p, condImageReady, corev1.ConditionFalse, reasonImagePulling).LastTransitionTime
	slotAt := slot.LastTransitionTime
	vmAt := requireCond(t, p, condVMReady, corev1.ConditionFalse, reasonColdBoot).LastTransitionTime
	schedAt := requireCond(t, p, corev1.PodScheduled, corev1.ConditionTrue, "").LastTransitionTime
	again, err := e.Get("default", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, again, condImageReady, corev1.ConditionFalse, reasonImagePulling).LastTransitionTime, imgAt) ||
		!sameTime(requireCond(t, again, condVMSlotAllocated, corev1.ConditionFalse, reasonWaitingSlot).LastTransitionTime, slotAt) ||
		!sameTime(requireCond(t, again, condVMReady, corev1.ConditionFalse, reasonColdBoot).LastTransitionTime, vmAt) {
		t.Fatal("re-reading status rewrote LastTransitionTime")
	}
	e.clock.(*manualClock).Advance(time.Minute)
	held, err := e.Get("default", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, held, condImageReady, corev1.ConditionFalse, reasonImagePulling).LastTransitionTime, imgAt) {
		t.Fatal("ImageReady LastTransitionTime moved without a status flip")
	}
	once.Do(func() { close(release) })
	running := waitPhase(t, e, "default", "pull", corev1.PodRunning)
	hasStandardConds(t, running)
	refuseSnapshot(t, running, ev)
	if !sameTime(requireCond(t, running, corev1.PodScheduled, corev1.ConditionTrue, "").LastTransitionTime, schedAt) {
		t.Fatal("PodScheduled LastTransitionTime moved when darwin conditions flipped")
	}
	gotImg := requireCond(t, running, condImageReady, corev1.ConditionTrue, reasonImagePulled)
	gotSlot := requireCond(t, running, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired)
	gotVM := requireCond(t, running, condVMReady, corev1.ConditionTrue, reasonColdBoot)
	if sameTime(gotImg.LastTransitionTime, imgAt) || sameTime(gotSlot.LastTransitionTime, slotAt) || sameTime(gotVM.LastTransitionTime, vmAt) {
		t.Fatal("LastTransitionTime stayed put across a status flip")
	}
	if gotSlot.Message != "slot=0" && gotSlot.Message != "slot=1" {
		t.Fatalf("slot message %q", gotSlot.Message)
	}
	if pull.early.Load() {
		t.Fatal("slot was taken before verify returned")
	}
	if rt.creates.Load() != 1 || e.slots.Used() != 1 {
		t.Fatalf("after pull creates=%d slots=%d", rt.creates.Load(), e.slots.Used())
	}
	stable, err := e.Get("default", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, stable, condImageReady, corev1.ConditionTrue, reasonImagePulled).LastTransitionTime, gotImg.LastTransitionTime) ||
		!sameTime(requireCond(t, stable, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).LastTransitionTime, gotSlot.LastTransitionTime) ||
		!sameTime(requireCond(t, stable, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, gotVM.LastTransitionTime) {
		t.Fatal("steady state rewrote LastTransitionTime")
	}
	e.clock.(*manualClock).Advance(time.Minute)
	later, err := e.Get("default", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, later, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, gotVM.LastTransitionTime) {
		t.Fatal("VMReady LastTransitionTime moved without a status flip")
	}
	for _, reason := range []string{reasonImagePulling, reasonImagePulled, reasonWaitingSlot, reasonSlotAcquired, reasonColdBoot} {
		if ev.count(reason) != 1 {
			t.Fatalf("event %s count %d, want 1", reason, ev.count(reason))
		}
	}
	if ev.warnCount(reasonImagePulling) != 0 || ev.warnCount(reasonImagePulled) != 0 || ev.warnCount(reasonSlotAcquired) != 0 {
		t.Fatal("success reasons were warnings")
	}
}

func TestFakeRuntimeConditionsAreCacheHitAndStable(t *testing.T) {
	ev := &condEvents{}
	e, clk := clockedEngine(t, fake.New(), ev)
	pod := samplePod("not-a-label", "uid-fake-cond")
	pod.Namespace = "team-a"
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "team-a", "not-a-label", corev1.PodRunning)
	hasStandardConds(t, p)
	refuseSnapshot(t, p, ev)
	requireCond(t, p, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	slot := requireCond(t, p, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired)
	requireCond(t, p, condVMReady, corev1.ConditionTrue, reasonColdBoot)
	if slot.Message != "slot=0" && slot.Message != "slot=1" {
		t.Fatalf("slot message %q", slot.Message)
	}
	clk.Advance(time.Minute)
	again, err := e.Get("team-a", "not-a-label")
	if err != nil {
		t.Fatal(err)
	}
	img := requireCond(t, p, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	vm := requireCond(t, p, condVMReady, corev1.ConditionTrue, reasonColdBoot)
	if !sameTime(requireCond(t, again, condImageReady, corev1.ConditionTrue, reasonImageCacheHit).LastTransitionTime, img.LastTransitionTime) ||
		!sameTime(requireCond(t, again, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).LastTransitionTime, slot.LastTransitionTime) ||
		!sameTime(requireCond(t, again, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, vm.LastTransitionTime) {
		t.Fatal("virtual time rewrote LastTransitionTime")
	}
	if ev.count(reasonImageCacheHit) != 1 || ev.count(reasonSlotAcquired) != 1 || ev.count(reasonColdBoot) != 1 {
		t.Fatalf("events %+v", ev.items)
	}
	if ev.count(reasonSnapshot) != 0 {
		t.Fatal("snapshot event")
	}
}

func TestTwoPodsTakeDistinctSlots(t *testing.T) {
	e, _ := clockedEngine(t, fake.New(), nil)
	if err := e.Create(context.Background(), samplePod("a", "uid-slot-a"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	if err := e.Create(context.Background(), samplePod("b", "uid-slot-b"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	pa := waitPhase(t, e, "default", "a", corev1.PodRunning)
	pb := waitPhase(t, e, "default", "b", corev1.PodRunning)
	sa := requireCond(t, pa, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).Message
	sb := requireCond(t, pb, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).Message
	if sa == sb || (sa != "slot=0" && sa != "slot=1") || (sb != "slot=0" && sb != "slot=1") {
		t.Fatalf("slots %q %q", sa, sb)
	}
	again, err := e.Get("default", "a")
	if err != nil {
		t.Fatal(err)
	}
	if requireCond(t, again, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).Message != sa {
		t.Fatal("slot index changed without a release")
	}
}

func TestImagePullAuthFailsPodAndReclaimsSlot(t *testing.T) {
	inner := fake.New()
	rt := &countRT{Runtime: inner}
	ev := &condEvents{}
	e, clk := clockedEngine(t, rt, ev)
	pull := &scriptPuller{errs: []error{errors.New("401 Unauthorized")}}
	e.puller = pull
	if err := e.Create(context.Background(), samplePod("auth", "uid-auth"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "auth", corev1.PodFailed)
	if p.Status.Reason != reasonImagePullFailure {
		t.Fatalf("reason %q message %q, want %s", p.Status.Reason, p.Status.Message, reasonImagePullFailure)
	}
	if clk.armed() {
		t.Fatal("auth failure armed a backoff timer")
	}
	if pull.Calls() != 1 {
		t.Fatalf("pull calls %d", pull.Calls())
	}
	if e.slots.Used() != 0 || rt.creates.Load() != 0 || inner.Starts() != 0 {
		t.Fatalf("auth failure took a slot: used=%d creates=%d starts=%d", e.slots.Used(), rt.creates.Load(), inner.Starts())
	}
	requireCond(t, p, condImageReady, corev1.ConditionFalse, reasonImagePullFailed)
	requireCond(t, p, condVMSlotAllocated, corev1.ConditionFalse, reasonWaitingSlot)
	requireCond(t, p, condVMReady, corev1.ConditionFalse, reasonColdBoot)
	if ev.warnCount(reasonImagePullFailed) != 1 {
		t.Fatalf("events %+v", ev.items)
	}
	if ev.count(reasonBootFailed) != 0 {
		t.Fatal("auth failure was reported as a boot failure")
	}
}

func TestImageSignatureFailureIsNotImagePullFailure(t *testing.T) {
	inner := fake.New()
	rt := &countRT{Runtime: inner}
	e, clk := clockedEngine(t, rt, nil)
	e.puller = &scriptPuller{errs: []error{imagepolicy.Invalid("no cosign signature for sha256:abc")}}
	if err := e.Create(context.Background(), samplePod("sig", "uid-sig-cond"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "sig", corev1.PodFailed)
	if p.Status.Reason != imagepolicy.ReasonInvalid {
		t.Fatalf("reason %q", p.Status.Reason)
	}
	if p.Status.Reason == reasonImagePullFailure {
		t.Fatal("signature failure was rewritten as ImagePullFailure")
	}
	if clk.armed() || e.slots.Used() != 0 || rt.creates.Load() != 0 {
		t.Fatalf("armed %v slots %d creates %d", clk.armed(), e.slots.Used(), rt.creates.Load())
	}
	requireCond(t, p, condImageReady, corev1.ConditionFalse, reasonImagePullFailed)
	vm := requireCond(t, p, condVMReady, corev1.ConditionFalse, reasonColdBoot)
	if vm.Reason == reasonBootFailed {
		t.Fatal("signature failure was a boot failure")
	}
}

func TestImagePullRetryExhaustionFailsPod(t *testing.T) {
	inner := fake.New()
	rt := &countRT{Runtime: inner}
	e, clk := clockedEngine(t, rt, nil)
	pull := &alwaysErrPuller{err: errors.New("dial tcp: i/o timeout")}
	e.puller = pull
	if err := e.Create(context.Background(), samplePod("ex", "uid-exhaust"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	const wantAttempts = 5
	for i := 1; i < wantAttempts; i++ {
		awaitBackoff(t, e, clk, "ex", 0)
		p, err := e.Get("default", "ex")
		if err != nil {
			t.Fatal(err)
		}
		if p.Status.Phase == corev1.PodFailed {
			t.Fatalf("failed on attempt %d: %s", i, p.Status.Message)
		}
		if e.slots.Used() != 0 || rt.creates.Load() != 0 {
			t.Fatalf("backoff holds a slot: used=%d creates=%d", e.slots.Used(), rt.creates.Load())
		}
		clk.Advance(30 * time.Second)
	}
	deadline := time.Now().Add(2 * time.Second)
	var last *corev1.Pod
	for time.Now().Before(deadline) {
		p, err := e.Get("default", "ex")
		if err != nil {
			t.Fatal(err)
		}
		last = p
		if p.Status.Phase == corev1.PodFailed {
			break
		}
		if clk.armed() {
			clk.Advance(30 * time.Second)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if last == nil || last.Status.Phase != corev1.PodFailed || last.Status.Reason != reasonImagePullFailure {
		phase, reason, msg := corev1.PodPhase(""), "", ""
		if last != nil {
			phase, reason, msg = last.Status.Phase, last.Status.Reason, last.Status.Message
		}
		t.Fatalf("phase %s reason %q message %q, want Failed %s", phase, reason, msg, reasonImagePullFailure)
	}
	if pull.Calls() != wantAttempts {
		t.Fatalf("pull calls %d, want %d", pull.Calls(), wantAttempts)
	}
	if e.slots.Used() != 0 || rt.creates.Load() != 0 || inner.Starts() != 0 {
		t.Fatalf("exhausted pull took a slot: used=%d creates=%d starts=%d", e.slots.Used(), rt.creates.Load(), inner.Starts())
	}
	requireCond(t, last, condImageReady, corev1.ConditionFalse, reasonImagePullFailed)
}

func TestSizeLimitStaysFailedNotImagePullFailure(t *testing.T) {
	rt := &countRT{Runtime: fake.New()}
	e, _ := clockedEngine(t, rt, nil)
	e.puller = &scriptPuller{errs: []error{errors.New("image exceeds the size limit")}}
	if err := e.Create(context.Background(), samplePod("big", "uid-big-pull"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "big", corev1.PodFailed)
	if p.Status.Reason != "Failed" {
		t.Fatalf("reason %q, a size limit is not an auth or retry failure", p.Status.Reason)
	}
	if e.slots.Used() != 0 || rt.creates.Load() != 0 {
		t.Fatalf("slots %d creates %d", e.slots.Used(), rt.creates.Load())
	}
}

// alwaysErrPuller fails every pull. A finite retry budget must stop it.
type alwaysErrPuller struct {
	err   error
	calls atomic.Int32
}

func (p *alwaysErrPuller) Pull(context.Context, string, image.RegistryCreds, bool) (image.LocalImage, error) {
	p.calls.Add(1)
	return image.LocalImage{}, p.err
}

func (p *alwaysErrPuller) Calls() int { return int(p.calls.Load()) }

type permCreate struct{ *fake.Runtime }

func (p permCreate) Create(context.Context, types.VMSpec) (runtime.Machine, error) {
	return nil, permanentErr("vm create refused")
}

func TestBootFailureConditionReclaimsSlot(t *testing.T) {
	ev := &condEvents{}
	e, clk := clockedEngine(t, permCreate{Runtime: fake.New()}, ev)
	if err := e.Create(context.Background(), samplePod("boot", "uid-boot-fail"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "boot", corev1.PodFailed)
	if clk.armed() {
		t.Fatal("permanent boot error armed a backoff timer")
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slot held after boot failure: %d", e.slots.Used())
	}
	requireCond(t, p, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	requireCond(t, p, condVMSlotAllocated, corev1.ConditionFalse, reasonWaitingSlot)
	requireCond(t, p, condVMReady, corev1.ConditionFalse, reasonBootFailed)
	if ev.warnCount(reasonBootFailed) != 1 {
		t.Fatalf("events %+v", ev.items)
	}
	if ev.count(reasonSnapshot) != 0 {
		t.Fatal("snapshot event")
	}
}

func TestSettledPodKeepsConditionTransitionTime(t *testing.T) {
	rt := fake.New()
	e, clk := clockedEngine(t, rt, nil)
	pod := samplePod("job", "uid-settled-cond")
	pod.Spec.RestartPolicy = corev1.RestartPolicyNever
	when := metav1.NewTime(time.Unix(1_700_000_000, 0).UTC())
	pod.Status = corev1.PodStatus{
		Phase:  corev1.PodSucceeded,
		Reason: "Completed",
		Conditions: []corev1.PodCondition{
			{Type: condImageReady, Status: corev1.ConditionTrue, Reason: reasonImageCacheHit, Message: "image is in the local cache", LastTransitionTime: when},
			{Type: condVMSlotAllocated, Status: corev1.ConditionFalse, Reason: reasonWaitingSlot, Message: "waiting for a local VM slot", LastTransitionTime: when},
			{Type: condVMReady, Status: corev1.ConditionFalse, Reason: reasonColdBoot, Message: "vm is not running", LastTransitionTime: when},
		},
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: "macos",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 0, Reason: "Completed",
			}},
		}},
	}
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := requireNotRunning(t, e, rt, "job", "Completed", corev1.PodSucceeded)
	for _, typ := range []corev1.PodConditionType{condImageReady, condVMSlotAllocated, condVMReady} {
		c := requireCond(t, p, typ, podCondStatus(pod, typ), podCondReason(pod, typ))
		if !sameTime(c.LastTransitionTime, when) {
			t.Fatalf("%s transition %s, want seeded %s", typ, c.LastTransitionTime, when)
		}
	}
	clk.Advance(time.Hour)
	again, err := e.Get("default", "job")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []corev1.PodConditionType{condImageReady, condVMSlotAllocated, condVMReady} {
		c := requireCond(t, again, typ, podCondStatus(pod, typ), podCondReason(pod, typ))
		if !sameTime(c.LastTransitionTime, when) {
			t.Fatalf("%s flapped to %s", typ, c.LastTransitionTime)
		}
	}
	if e.slots.Used() != 0 {
		t.Fatalf("settled pod holds a slot: %d", e.slots.Used())
	}
}

func podCondStatus(pod *corev1.Pod, typ corev1.PodConditionType) corev1.ConditionStatus {
	c, _ := findCond(pod, typ)
	return c.Status
}

func podCondReason(pod *corev1.Pod, typ corev1.PodConditionType) string {
	c, _ := findCond(pod, typ)
	return c.Reason
}

func sameTime(a, b metav1.Time) bool { return a.Equal(&b) }

func TestWarmAdoptDoesNotFlapReadyConditions(t *testing.T) {
	ev := &condEvents{}
	e, _, _ := warmEngine(t, 2, 1, warmImg)
	waitFor(t, "warm VM", func() bool { return e.warm.len() == 1 })
	clk := newManualClock(time.Now())
	e.clock = clk
	e.events = ev
	pod := samplePod("hot", "uid-hot-cond")
	pod.Spec.Containers[0].Image = warmImg
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "hot", corev1.PodRunning)
	refuseSnapshot(t, p, ev)
	requireCond(t, p, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	requireCond(t, p, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired)
	vm := requireCond(t, p, condVMReady, corev1.ConditionTrue, reasonColdBoot)
	clk.Advance(time.Minute)
	again, err := e.Get("default", "hot")
	if err != nil {
		t.Fatal(err)
	}
	img := requireCond(t, p, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	if !sameTime(requireCond(t, again, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, vm.LastTransitionTime) ||
		!sameTime(requireCond(t, again, condImageReady, corev1.ConditionTrue, reasonImageCacheHit).LastTransitionTime, img.LastTransitionTime) {
		t.Fatal("warm adopt rewrote LastTransitionTime")
	}
	if ev.count(reasonColdBoot) != 1 || ev.count(reasonSnapshot) != 0 {
		t.Fatalf("events %+v", ev.items)
	}
}

func TestRecoveredVMDoesNotFlapConditions(t *testing.T) {
	leakcheck.Check(t)
	dir := shortRunDir(t)
	sup := startSup(t, dir, 0, true)
	cache := t.TempDir()
	e1, _ := supEngine(t, cache, dir, false)
	ev1 := &condEvents{}
	e1.events = ev1
	if err := e1.Create(context.Background(), supPod("keep", "uid-keep"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	running := waitSupRunning(t, e1, "keep")
	img := requireCond(t, running, condImageReady, corev1.ConditionTrue, reasonImageCacheHit)
	slot := requireCond(t, running, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired)
	vm := requireCond(t, running, condVMReady, corev1.ConditionTrue, reasonColdBoot)
	writePodMarker(t, cache, "uid-keep")
	crashEngine(t, e1)

	e2, _ := supEngine(t, cache, dir, false)
	t.Cleanup(func() { _ = e2.Close() })
	ev2 := &condEvents{}
	e2.events = ev2
	replay := replaySupPod("keep", "uid-keep")
	replay.Status = *running.Status.DeepCopy()
	replay.Status.ContainerStatuses = runningStatus(2).ContainerStatuses
	if err := e2.Create(context.Background(), replay, Credentials{}); err != nil {
		t.Fatal(err)
	}
	early, err := e2.Get("default", "keep")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, early, condImageReady, corev1.ConditionTrue, reasonImageCacheHit).LastTransitionTime, img.LastTransitionTime) ||
		!sameTime(requireCond(t, early, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).LastTransitionTime, slot.LastTransitionTime) ||
		!sameTime(requireCond(t, early, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, vm.LastTransitionTime) {
		t.Fatalf("reattach flapped conditions before Running: %+v", early.Status.Conditions)
	}
	again := waitSupRunning(t, e2, "keep")
	if !sameTime(requireCond(t, again, condImageReady, corev1.ConditionTrue, reasonImageCacheHit).LastTransitionTime, img.LastTransitionTime) ||
		!sameTime(requireCond(t, again, condVMSlotAllocated, corev1.ConditionTrue, reasonSlotAcquired).LastTransitionTime, slot.LastTransitionTime) ||
		!sameTime(requireCond(t, again, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, vm.LastTransitionTime) {
		t.Fatalf("reattach flapped conditions: %+v", again.Status.Conditions)
	}
	third, err := e2.Get("default", "keep")
	if err != nil {
		t.Fatal(err)
	}
	if !sameTime(requireCond(t, third, condVMReady, corev1.ConditionTrue, reasonColdBoot).LastTransitionTime, vm.LastTransitionTime) {
		t.Fatal("second read after recover moved VMReady")
	}
	if ev2.count(reasonColdBoot) != 0 || ev2.count(reasonSlotAcquired) != 0 || ev2.count(reasonImageCacheHit) != 0 {
		t.Fatalf("recover re-emitted steady events %+v", ev2.items)
	}
	if sup.rt.Starts() != 1 {
		t.Fatalf("reattach booted a new VM: starts %d", sup.rt.Starts())
	}
}
