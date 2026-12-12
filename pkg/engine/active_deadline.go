package engine

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mlvea/darwin-node/pkg/config"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ReasonDeadlineExceeded is the kubelet reason for a pod that stayed
	// active longer than its deadline. The phase is Failed.
	ReasonDeadlineExceeded = "DeadlineExceeded"

	// ReasonActiveDeadlineDefaulted is a Normal event. The pod omitted
	// spec.activeDeadlineSeconds and the node ceiling supplied one.
	ReasonActiveDeadlineDefaulted = "ActiveDeadlineDefaulted"

	// ReasonActiveDeadlineClamped is a Warning event. The pod asked for a
	// longer deadline than this node allows.
	ReasonActiveDeadlineClamped = "ActiveDeadlineClamped"

	// ActiveDeadlineMessage is the kubelet status text for ReasonDeadlineExceeded.
	ActiveDeadlineMessage = "Pod was active on the node longer than the specified deadline"
)

// DeadlineEffect says whether the node ceiling changed the pod's deadline.
// The API object is not mutated; the effect is local to this process.
type DeadlineEffect int

const (
	// DeadlineUnchanged means the spec is used as written, or there is no
	// deadline because the spec is unset and the ceiling is disabled.
	DeadlineUnchanged DeadlineEffect = iota
	// DeadlineDefaulted means the spec was unset and the ceiling applies.
	DeadlineDefaulted
	// DeadlineClamped means the spec was longer than the ceiling.
	DeadlineClamped
)

// maxDeadlineSeconds is the largest spec value that fits in a time.Duration.
// A larger value cannot be added to a start time, so with the ceiling
// disabled it is treated as no practical deadline.
const maxDeadlineSeconds = int64(math.MaxInt64 / int64(time.Second))

// EffectiveActiveDeadline is the deadline this node enforces.
// enforced is false when the pod has no deadline.
// A spec of zero is enforced and expires as soon as the pod has a start time.
// Comparison is in whole seconds so a huge spec cannot overflow a duration.
func EffectiveActiveDeadline(spec *int64, ceiling time.Duration) (d time.Duration, effect DeadlineEffect, enforced bool) {
	if ceiling < 0 {
		ceiling = 0
	}
	if spec == nil {
		if ceiling == 0 {
			return 0, DeadlineUnchanged, false
		}
		return ceiling, DeadlineDefaulted, true
	}
	secs := *spec
	if secs < 0 {
		secs = 0
	}
	if ceiling == 0 {
		got, ok := secondsDuration(secs)
		if !ok {
			return 0, DeadlineUnchanged, false
		}
		return got, DeadlineUnchanged, true
	}
	if secs > int64(ceiling/time.Second) {
		return ceiling, DeadlineClamped, true
	}
	got, ok := secondsDuration(secs)
	if !ok {
		return ceiling, DeadlineClamped, true
	}
	return got, DeadlineUnchanged, true
}

func secondsDuration(secs int64) (time.Duration, bool) {
	if secs < 0 {
		return 0, true
	}
	if secs > maxDeadlineSeconds {
		return 0, false
	}
	return time.Duration(secs) * time.Second, true
}

func formatDeadline(d time.Duration) string {
	if d > 0 && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	}
	return d.String()
}

func deadlineAdmissionMessage(effect DeadlineEffect, spec *int64, limit time.Duration) string {
	shown := formatDeadline(limit)
	switch effect {
	case DeadlineDefaulted:
		return fmt.Sprintf("active deadline defaulted to %s because spec.activeDeadlineSeconds is unset", shown)
	case DeadlineClamped:
		was := int64(0)
		if spec != nil {
			was = *spec
		}
		return fmt.Sprintf("active deadline clamped from %ds to %s because spec.activeDeadlineSeconds exceeds the node ceiling", was, shown)
	default:
		return ""
	}
}

// deadlineTrack is the per-pod deadline state. It lives outside podRecord
// and Engine so those structs stay free of this feature.
type deadlineTrack struct {
	fired     atomic.Bool
	startLive atomic.Bool
	mu        sync.Mutex
	stop      func()
}

// deadlineTracks and deadlineAnnounced are keyed by engine pointer and pod UID.
var (
	deadlineTracks    sync.Map
	deadlineAnnounced sync.Map
)

func deadlineKey(e *Engine, uid string) string {
	return fmt.Sprintf("%p\x00%s", e, uid)
}

func (e *Engine) recordUID(rec *podRecord) string {
	if e == nil || rec == nil {
		return ""
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.pod == nil {
		return ""
	}
	return string(rec.pod.UID)
}

func (e *Engine) loadTrack(rec *podRecord, create bool) *deadlineTrack {
	uid := e.recordUID(rec)
	if e == nil || uid == "" {
		return nil
	}
	key := deadlineKey(e, uid)
	if create {
		v, _ := deadlineTracks.LoadOrStore(key, &deadlineTrack{})
		return v.(*deadlineTrack)
	}
	v, ok := deadlineTracks.Load(key)
	if !ok {
		return nil
	}
	return v.(*deadlineTrack)
}

// AnnounceActiveDeadline emits ActiveDeadlineDefaulted or
// ActiveDeadlineClamped once per pod. It does not change the pod and it
// does not take a VM slot. The provider calls it before Create. start
// calls it again; the second call is a no-op.
func (e *Engine) AnnounceActiveDeadline(ctx context.Context, pod *corev1.Pod) {
	if e == nil || pod == nil || pod.UID == "" || e.events == nil {
		return
	}
	key := deadlineKey(e, string(pod.UID))
	if _, loaded := deadlineAnnounced.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	limit, effect, _ := EffectiveActiveDeadline(pod.Spec.ActiveDeadlineSeconds, config.MaxActiveDeadline())
	msg := deadlineAdmissionMessage(effect, pod.Spec.ActiveDeadlineSeconds, limit)
	switch effect {
	case DeadlineDefaulted:
		e.events.Normal(ctx, ReasonActiveDeadlineDefaulted, msg)
	case DeadlineClamped:
		e.events.Warn(ctx, ReasonActiveDeadlineClamped, msg)
	}
}

// trackActiveDeadline pins status.startTime, announces a ceiling change,
// and arms the wait. An already-expired pod is cancelled and left for the
// caller to publish, before a slot is taken.
func (e *Engine) trackActiveDeadline(ctx context.Context, rec *podRecord) {
	if e == nil || rec == nil {
		return
	}
	e.pinStartTime(rec)
	e.AnnounceActiveDeadline(ctx, e.recordPod(rec))
	st := e.loadTrack(rec, true)
	if st == nil {
		return
	}
	st.startLive.Store(true)
	if e.pastActiveDeadline(rec) {
		st.fired.Store(true)
		e.cancelPod(rec)
		return
	}
	e.armActiveDeadline(rec)
	if st.fired.Load() {
		e.cancelPod(rec)
	}
}

// finishActiveDeadline runs when start returns. A deadline that fired
// while start was still inside pull or boot is published here, after
// start has left those calls, so the slot is not taken afterwards.
func (e *Engine) finishActiveDeadline(rec *podRecord) {
	st := e.loadTrack(rec, false)
	if st == nil {
		return
	}
	st.startLive.Store(false)
	if st.fired.Load() || e.pastActiveDeadline(rec) {
		st.fired.Store(true)
		e.publishActiveDeadline(rec)
	}
}

func (e *Engine) recordPod(rec *podRecord) *corev1.Pod {
	if rec == nil {
		return nil
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.pod
}

// pinStartTime records the kubelet start time once. A restarted or adopted
// pod keeps status.startTime. A new pod uses the engine clock, not the
// wall clock, so a virtual clock and the deadline agree.
func (e *Engine) pinStartTime(rec *podRecord) {
	if e == nil || rec == nil {
		return
	}
	now := metav1.NewTime(e.now())
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.startedAt != nil {
		return
	}
	if rec.pod != nil && rec.pod.Status.StartTime != nil {
		st := *rec.pod.Status.StartTime
		rec.startedAt = &st
		return
	}
	rec.startedAt = &now
}

func (e *Engine) pastActiveDeadline(rec *podRecord) bool {
	when, ok := e.activeDeadlineAt(rec)
	if !ok {
		return false
	}
	return !e.now().Before(when)
}

func (e *Engine) activeDeadlineAt(rec *podRecord) (time.Time, bool) {
	if e == nil || rec == nil {
		return time.Time{}, false
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return e.activeDeadlineAtLocked(rec)
}

// activeDeadlineAtLocked is the deadline instant. The caller holds rec.mu.
func (e *Engine) activeDeadlineAtLocked(rec *podRecord) (time.Time, bool) {
	if rec == nil || rec.pod == nil || rec.startedAt == nil {
		return time.Time{}, false
	}
	d, _, ok := EffectiveActiveDeadline(rec.pod.Spec.ActiveDeadlineSeconds, config.MaxActiveDeadline())
	if !ok {
		return time.Time{}, false
	}
	return rec.startedAt.Add(d), true
}

func (e *Engine) deadlineFired(rec *podRecord) bool {
	st := e.loadTrack(rec, false)
	return st != nil && st.fired.Load()
}

// deadlineOwns reports that a failure should be published as DeadlineExceeded
// rather than as the error that happened to surface when the context died.
func (e *Engine) deadlineOwns(rec *podRecord) bool {
	return e.deadlineFired(rec) || e.pastActiveDeadline(rec)
}

func (e *Engine) giveUpForDeadline(rec *podRecord) bool {
	if !e.deadlineOwns(rec) {
		return false
	}
	e.onActiveDeadline(rec)
	e.publishActiveDeadline(rec)
	return true
}

func (e *Engine) observeActiveDeadline(rec *podRecord) bool {
	if !e.deadlineOwns(rec) {
		return true
	}
	e.onActiveDeadline(rec)
	e.publishActiveDeadline(rec)
	return false
}

func (e *Engine) onActiveDeadline(rec *podRecord) {
	st := e.loadTrack(rec, false)
	if st == nil {
		return
	}
	if !st.fired.CompareAndSwap(false, true) {
		e.cancelPod(rec)
		return
	}
	e.haltActiveDeadline(rec)
	e.cancelPod(rec)
	// start is still inside pull or boot. Publishing Failed here would let
	// start continue and create a VM after the pod is already terminal.
	// finishActiveDeadline publishes after start returns.
	if st.startLive.Load() {
		return
	}
	e.publishActiveDeadline(rec)
}

// deadlineStatusError is the pod-status sentence kubelet uses for
// DeadlineExceeded. It stays capitalized because that sentence is the
// status message, not a wrapped Go error.
type deadlineStatusError struct{}

func (deadlineStatusError) Error() string { return ActiveDeadlineMessage }

func (e *Engine) publishActiveDeadline(rec *podRecord) {
	if e == nil || rec == nil {
		return
	}
	e.failWith(rec, ReasonDeadlineExceeded, deadlineStatusError{})
}

func (e *Engine) cancelPod(rec *podRecord) {
	if rec == nil {
		return
	}
	rec.mu.Lock()
	cancel := rec.cancel
	rec.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) haltActiveDeadline(rec *podRecord) {
	e.haltActiveDeadlineUID(e.recordUID(rec))
}

// haltActiveDeadlineUID stops the wait without locking the pod record.
// Delete calls it while rec.mu is held; recordUID would deadlock there.
func (e *Engine) haltActiveDeadlineUID(uid string) {
	if e == nil || uid == "" {
		return
	}
	v, ok := deadlineTracks.Load(deadlineKey(e, uid))
	if !ok {
		return
	}
	st, _ := v.(*deadlineTrack)
	if st == nil {
		return
	}
	st.mu.Lock()
	stop := st.stop
	st.stop = nil
	st.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (e *Engine) armActiveDeadline(rec *podRecord) {
	when, ok := e.activeDeadlineAt(rec)
	if !ok {
		return
	}
	st := e.loadTrack(rec, false)
	if st == nil {
		return
	}
	var stop func()
	switch c := e.clock.(type) {
	case *VirtualClock:
		// Not a probe timer. PendingTimersForTest and nudgeWatch count
		// those, and a 90 minute waiter would make them fire early.
		stop = c.watchDeadline(when, func() { e.onActiveDeadline(rec) })
	case nil:
		delay := when.Sub(e.now())
		if delay < 0 {
			delay = 0
		}
		timer := time.AfterFunc(delay, func() { e.onActiveDeadline(rec) })
		stop = func() { timer.Stop() }
	default:
		// manualClock and other test clocks wake the existing watch, which
		// calls observeActiveDeadline. A second waiter would be counted by
		// armed() and Advance would treat it as the probe timer.
		return
	}
	st.mu.Lock()
	prev := st.stop
	st.stop = stop
	st.mu.Unlock()
	if prev != nil {
		prev()
	}
}

// deadlineSub is a virtual-clock wait that is not one of c.waiters.
type deadlineSub struct {
	when time.Time
	fn   func()
	dead atomic.Bool
}

type deadlineSubs struct {
	mu   sync.Mutex
	list []*deadlineSub
}

var virtualDeadlineSubs sync.Map // *VirtualClock -> *deadlineSubs

func loadDeadlineSubs(c *VirtualClock) *deadlineSubs {
	v, _ := virtualDeadlineSubs.LoadOrStore(c, &deadlineSubs{})
	return v.(*deadlineSubs)
}

// watchDeadline fires fn when Advance moves Now to when or beyond.
// The callback runs on the Advance goroutine, without c.mu held.
func (c *VirtualClock) watchDeadline(when time.Time, fn func()) func() {
	if c == nil || fn == nil {
		return func() {}
	}
	sub := &deadlineSub{when: when, fn: fn}
	bag := loadDeadlineSubs(c)
	bag.mu.Lock()
	bag.list = append(bag.list, sub)
	bag.mu.Unlock()
	if !c.Now().Before(when) && sub.dead.CompareAndSwap(false, true) {
		fn()
	}
	return func() { sub.dead.Store(true) }
}

// notifyVirtualDeadline delivers deadline subscriptions that Advance made due.
// It is called after c.mu is released.
func notifyVirtualDeadline(c *VirtualClock, now time.Time) {
	if c == nil {
		return
	}
	v, ok := virtualDeadlineSubs.Load(c)
	if !ok {
		return
	}
	bag := v.(*deadlineSubs)
	bag.mu.Lock()
	keep := bag.list[:0]
	var due []func()
	for _, sub := range bag.list {
		if sub == nil || sub.dead.Load() {
			continue
		}
		if !now.Before(sub.when) && sub.dead.CompareAndSwap(false, true) {
			due = append(due, sub.fn)
			continue
		}
		keep = append(keep, sub)
	}
	bag.list = keep
	bag.mu.Unlock()
	for _, fn := range due {
		if fn != nil {
			fn()
		}
	}
}
