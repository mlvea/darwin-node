package engine

import (
	"context"
	"fmt"

	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Pod condition types and reasons published on every darwin pod. The
// same reason is used on the matching Event. SnapshotRestored is reserved
// for a restore path that does not exist yet; this process does not emit it.
const (
	condImageReady      corev1.PodConditionType = "darwin.node/ImageReady"
	condVMSlotAllocated corev1.PodConditionType = "darwin.node/VMSlotAllocated"
	condVMReady         corev1.PodConditionType = "darwin.node/VMReady"

	reasonImageCacheHit    = "ImageCacheHit"
	reasonImagePulled      = "ImagePulled"
	reasonImagePulling     = "ImagePulling"
	reasonImagePullFailed  = "ImagePullFailed"
	reasonSlotAcquired     = "SlotAcquired"
	reasonWaitingSlot      = "WaitingForLocalSlot"
	reasonColdBoot         = "ColdBootAdopted"
	reasonSnapshot         = "SnapshotRestored"
	reasonBootFailed       = "BootFailed"
	reasonImagePullFailure = "ImagePullFailure"
)

const (
	msgPulling      = "pulling image"
	msgImageCache   = "image is in the local cache"
	msgImagePulled  = "image pull finished"
	msgImageFailed  = "image pull failed"
	msgWaitingSlot  = "waiting for a local VM slot"
	msgGuestReady   = "guest agent ready"
	msgVMNotReady   = "vm not ready"
	msgVMNotRunning = "vm is not running"
	msgBootFailed   = "vm boot failed"
)

type lifeEvent struct {
	warn    bool
	reason  string
	message string
}

// darwinConditionsLocked appends the three darwin conditions. The caller
// holds rec.mu. LastTransitionTime moves only when the condition status
// flips. A status already present on the API object is kept, so Recover
// and Adopt do not flap a condition that was True.
func (e *Engine) darwinConditionsLocked(rec *podRecord, now metav1.Time) []corev1.PodCondition {
	if e == nil || rec == nil {
		return nil
	}
	uid := podUID(rec)
	held := e.slotHeld(uid)
	imgSt, imgReason, imgMsg := e.imageCond(rec, uid, held)
	slotSt, slotReason, slotMsg := e.slotCond(rec, uid, held)
	vmSt, vmReason, vmMsg := e.vmCond(rec, uid, held)
	return []corev1.PodCondition{
		e.finishCond(rec, condImageReady, imgSt, imgReason, imgMsg, now),
		e.finishCond(rec, condVMSlotAllocated, slotSt, slotReason, slotMsg, now),
		e.finishCond(rec, condVMReady, vmSt, vmReason, vmMsg, now),
	}
}

func (e *Engine) imageCond(rec *podRecord, uid string, held bool) (corev1.ConditionStatus, string, string) {
	kind := e.pullKindOf(uid)
	seed, seeded := podCond(rec.pod, condImageReady)
	switch kind {
	case pullActive:
		if !held {
			return corev1.ConditionFalse, reasonImagePulling, msgPulling
		}
	case pullFailed:
		return corev1.ConditionFalse, reasonImagePullFailed, imageFailMessage(rec)
	case pullCache:
		return corev1.ConditionTrue, reasonImageCacheHit, msgImageCache
	case pullFetched:
		return corev1.ConditionTrue, reasonImagePulled, msgImagePulled
	}
	if rec.warmDir != "" {
		return corev1.ConditionTrue, reasonImageCacheHit, msgImageCache
	}
	if rec.phase == corev1.PodFailed && imageTerminalReason(rec.reason) {
		return corev1.ConditionFalse, reasonImagePullFailed, imageFailMessage(rec)
	}
	if seeded && kind == pullNone {
		switch {
		case seed.Status == corev1.ConditionTrue && (seed.Reason == reasonImageCacheHit || seed.Reason == reasonImagePulled):
			return seed.Status, seed.Reason, condMessage(seed, msgImageCache)
		case seed.Status == corev1.ConditionFalse && seed.Reason == reasonImagePullFailed && terminalPhase(rec.phase):
			return corev1.ConditionFalse, reasonImagePullFailed, imageFailMessage(rec)
		case seed.Status == corev1.ConditionFalse && seed.Reason == reasonImagePulling && e.pullsImages() && rec.phase == corev1.PodPending && !held:
			return corev1.ConditionFalse, reasonImagePulling, msgPulling
		}
	}
	if e.pullsImages() && rec.phase == corev1.PodPending && !held {
		return corev1.ConditionFalse, reasonImagePulling, msgPulling
	}
	return corev1.ConditionTrue, reasonImageCacheHit, msgImageCache
}

func (e *Engine) slotCond(rec *podRecord, uid string, held bool) (corev1.ConditionStatus, string, string) {
	seed, seeded := podCond(rec.pod, condVMSlotAllocated)
	// Sticky, Running, or a seeded acquire on a live VM. A Start that
	// still might roll the slot back does not match: the condition stays
	// WaitingForLocalSlot until the attempt is committed.
	committed := e.slotSticky(uid) || rec.phase == corev1.PodRunning ||
		(seeded && seed.Status == corev1.ConditionTrue && seed.Reason == reasonSlotAcquired && rec.machine != nil && !terminalPhase(rec.phase))
	if held && committed {
		e.noteSlotSticky(uid)
		if idx := e.assignSlot(uid); idx >= 0 {
			return corev1.ConditionTrue, reasonSlotAcquired, fmt.Sprintf("slot=%d", idx)
		}
	}
	return corev1.ConditionFalse, reasonWaitingSlot, msgWaitingSlot
}

func (e *Engine) vmCond(rec *podRecord, uid string, held bool) (corev1.ConditionStatus, string, string) {
	failed, noted, adopted := e.bootFlags(uid)
	seed, seeded := podCond(rec.pod, condVMReady)
	if failed && !adopted {
		return corev1.ConditionFalse, reasonBootFailed, bootFailMessage(rec)
	}
	ready := rec.phase == corev1.PodRunning && rec.agentOK && rec.machine != nil
	if ready {
		e.markAdopted(uid)
		if seeded && seed.Status == corev1.ConditionTrue && seed.Reason == reasonSnapshot {
			return corev1.ConditionTrue, reasonSnapshot, condMessage(seed, msgGuestReady)
		}
		return corev1.ConditionTrue, reasonColdBoot, msgGuestReady
	}
	// A reattached VM is already up. Keep the status the API object had
	// so the redial does not publish False and then True.
	if seeded && seed.Status == corev1.ConditionTrue && !failed && !terminalPhase(rec.phase) && (rec.machine != nil || held) {
		reason := seed.Reason
		if reason == "" {
			reason = reasonColdBoot
		}
		return corev1.ConditionTrue, reason, condMessage(seed, msgGuestReady)
	}
	if rec.phase == corev1.PodFailed && noted && !adopted {
		return corev1.ConditionFalse, reasonBootFailed, bootFailMessage(rec)
	}
	if terminalPhase(rec.phase) {
		return corev1.ConditionFalse, reasonColdBoot, msgVMNotRunning
	}
	return corev1.ConditionFalse, reasonColdBoot, msgVMNotReady
}

func (e *Engine) finishCond(rec *podRecord, typ corev1.PodConditionType, st corev1.ConditionStatus, reason, msg string, now metav1.Time) corev1.PodCondition {
	seed, ok := podCond(rec.pod, typ)
	var seededAt metav1.Time
	if ok && seed.Status == st && !seed.LastTransitionTime.IsZero() {
		seededAt = seed.LastTransitionTime
	}
	at := stampDarwin(rec, typ, st, now, seededAt)
	e.queueDarwinEvent(rec, typ, st, reason, msg)
	return corev1.PodCondition{Type: typ, Status: st, Reason: reason, Message: msg, LastTransitionTime: at}
}

// stampDarwin keeps a transition time that arrived on the pod, and
// otherwise delegates to stampTransition. Reason changes do not move the
// time; only a status change does.
func stampDarwin(rec *podRecord, typ corev1.PodConditionType, st corev1.ConditionStatus, now, seed metav1.Time) metav1.Time {
	if rec == nil {
		return now
	}
	if rec.transitions == nil {
		rec.transitions = map[corev1.PodConditionType]condTransition{}
	}
	if _, exists := rec.transitions[typ]; !exists && !seed.IsZero() {
		rec.transitions[typ] = condTransition{status: st, at: seed}
	}
	return stampTransition(rec, typ, st, now)
}

func (e *Engine) queueDarwinEvent(rec *podRecord, typ corev1.PodConditionType, st corev1.ConditionStatus, reason, msg string) {
	if e == nil || !shouldEmitDarwin(reason, st) {
		return
	}
	uid := podUID(rec)
	if uid == "" || reason == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.emitted == nil {
		l.emitted = map[string]string{}
	}
	key := uid + "\x00" + string(typ)
	sig := string(st) + "\x00" + reason
	if l.emitted[key] == sig {
		return
	}
	first := l.emitted[key] == ""
	l.emitted[key] = sig
	if first {
		if seed, ok := podCond(rec.pod, typ); ok && seed.Status == st && seed.Reason == reason {
			return
		}
	}
	if l.pending == nil {
		l.pending = map[string][]lifeEvent{}
	}
	l.pending[uid] = append(l.pending[uid], lifeEvent{
		warn:    reason == reasonImagePullFailed || reason == reasonBootFailed,
		reason:  reason,
		message: msg,
	})
}

func (e *Engine) drainDarwinEvents(uid string) []lifeEvent {
	if e == nil || uid == "" {
		return nil
	}
	l := lifeFor(e)
	l.mu.Lock()
	defer l.mu.Unlock()
	ev := l.pending[uid]
	delete(l.pending, uid)
	return ev
}

func (e *Engine) emitDarwinEvents(ev []lifeEvent) {
	if e == nil || e.events == nil || len(ev) == 0 {
		return
	}
	for _, item := range ev {
		if item.warn {
			e.events.Warn(context.Background(), item.reason, item.message)
			continue
		}
		e.events.Normal(context.Background(), item.reason, item.message)
	}
}

func shouldEmitDarwin(reason string, st corev1.ConditionStatus) bool {
	switch reason {
	case reasonImagePulling, reasonWaitingSlot, reasonImagePullFailed, reasonBootFailed:
		return true
	case reasonImageCacheHit, reasonImagePulled, reasonSlotAcquired, reasonColdBoot, reasonSnapshot:
		return st == corev1.ConditionTrue
	default:
		return false
	}
}

func (e *Engine) pullsImages() bool {
	return e != nil && e.rt != nil && e.rt.Name() == types.RuntimeVZ
}

func podUID(rec *podRecord) string {
	if rec == nil || rec.pod == nil {
		return ""
	}
	return string(rec.pod.UID)
}

func podCond(pod *corev1.Pod, typ corev1.PodConditionType) (corev1.PodCondition, bool) {
	if pod == nil {
		return corev1.PodCondition{}, false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == typ {
			return c, true
		}
	}
	return corev1.PodCondition{}, false
}

func condMessage(c corev1.PodCondition, fallback string) string {
	if c.Message != "" {
		return c.Message
	}
	return fallback
}

func imageFailMessage(rec *podRecord) string {
	if rec != nil && rec.message != "" {
		return rec.message
	}
	return msgImageFailed
}

func bootFailMessage(rec *podRecord) string {
	if rec != nil && rec.message != "" {
		return rec.message
	}
	return msgBootFailed
}

func terminalPhase(phase corev1.PodPhase) bool {
	return phase == corev1.PodFailed || phase == corev1.PodSucceeded
}

func (e *Engine) slotHeld(uid string) bool {
	return e != nil && e.slots != nil && uid != "" && e.slots.Holds(uid)
}
