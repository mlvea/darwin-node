package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mlvea/darwin-node/pkg/image"

	corev1 "k8s.io/api/core/v1"
)

// FairnessUpdate is one sample of slot and image telemetry. Label values
// are namespace, slot index, phase, cache result, and boot mode. Pod names
// are not included. The sink must not call back into the engine.
type FairnessUpdate struct {
	Allocatable   float64
	SlotInUse     [2]float64
	Stage1Pulling float64
	Occupied      []SlotOccupancy
	BootToAdopt   []BootAdoptSample
	CacheLookups  []string
}

// SlotOccupancy is seconds a namespace held one slot in one phase since
// the previous sample. Phase is boot, workload, or teardown.
type SlotOccupancy struct {
	Namespace string
	Slot      string
	Phase     string
	Seconds   float64
}

// BootAdoptSample is one VM from Start commit to guest-agent ready.
// Mode is cold. restore is reserved and is not produced.
type BootAdoptSample struct {
	Mode    string
	Seconds float64
}

const (
	phaseBoot     = "boot"
	phaseWorkload = "workload"
	phaseTeardown = "teardown"
)

type pullKind int

const (
	pullNone pullKind = iota
	pullActive
	pullCache
	pullFetched
	pullFailed
)

// engineLife is per engine, keyed by pointer, so parallel tests do not
// share slot indexes and a closed engine can drop its maps.
type engineLife struct {
	mu         sync.Mutex
	slotIndex  map[string]int
	slotOwner  [2]string
	pull       map[string]pullKind
	sticky     map[string]bool
	bootStart  map[string]time.Time
	bootDone   map[string]bool
	bootFailed map[string]bool
	bootNoted  map[string]bool
	adopted    map[string]bool
	warmNoted  map[string]bool
	emitted    map[string]string
	pending    map[string][]lifeEvent
	occ        map[string]*occTrack
}

type occTrack struct {
	since time.Time
	phase string
	ns    string
	slot  string
}

var (
	lifeMu sync.Mutex
	lives  = map[string]*engineLife{}
	sinks  = map[string]func(FairnessUpdate){}
)

func lifeID(e *Engine) string { return fmt.Sprintf("%p", e) }

func newEngineLife() *engineLife {
	return &engineLife{
		slotIndex:  map[string]int{},
		pull:       map[string]pullKind{},
		sticky:     map[string]bool{},
		bootStart:  map[string]time.Time{},
		bootDone:   map[string]bool{},
		bootFailed: map[string]bool{},
		bootNoted:  map[string]bool{},
		adopted:    map[string]bool{},
		warmNoted:  map[string]bool{},
		emitted:    map[string]string{},
		pending:    map[string][]lifeEvent{},
		occ:        map[string]*occTrack{},
	}
}

func lifeFor(e *Engine) *engineLife {
	if e == nil {
		return newEngineLife()
	}
	id := lifeID(e)
	lifeMu.Lock()
	defer lifeMu.Unlock()
	if l := lives[id]; l != nil {
		return l
	}
	l := newEngineLife()
	if e.draining.Load() {
		return l
	}
	lives[id] = l
	return l
}

func (e *Engine) clearPodLifecycle() {
	if e == nil {
		return
	}
	id := lifeID(e)
	lifeMu.Lock()
	delete(lives, id)
	delete(sinks, id)
	lifeMu.Unlock()
}

// SetFairnessSink installs the per-engine sampler. A nil sink clears it.
// The process-global image cache observer is separate: warm adopt reports
// hit_warm through this sink so image-package tests do not share it.
func (e *Engine) SetFairnessSink(fn func(FairnessUpdate)) {
	if e == nil {
		return
	}
	lifeMu.Lock()
	defer lifeMu.Unlock()
	if fn == nil {
		delete(sinks, lifeID(e))
		return
	}
	sinks[lifeID(e)] = fn
}

func (e *Engine) fairnessSink() func(FairnessUpdate) {
	if e == nil {
		return nil
	}
	lifeMu.Lock()
	defer lifeMu.Unlock()
	return sinks[lifeID(e)]
}

func (e *Engine) beginImagePull(uid string) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	if l.pull[uid] == pullNone || l.pull[uid] == pullActive {
		l.pull[uid] = pullActive
	}
	l.mu.Unlock()
}

func (e *Engine) setPullKind(uid string, kind pullKind) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	if l.pull[uid] != pullFailed {
		l.pull[uid] = kind
	}
	l.mu.Unlock()
}

func (e *Engine) noteImagePullFailed(uid string) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	l.pull[uid] = pullFailed
	l.mu.Unlock()
}

func (e *Engine) pullKindOf(uid string) pullKind {
	if e == nil || uid == "" {
		return pullNone
	}
	l := lifeFor(e)
	l.mu.Lock()
	k := l.pull[uid]
	l.mu.Unlock()
	return k
}

func (e *Engine) noteSlotSticky(uid string) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	l.sticky[uid] = true
	l.mu.Unlock()
}

func (e *Engine) slotSticky(uid string) bool {
	if e == nil || uid == "" {
		return false
	}
	l := lifeFor(e)
	l.mu.Lock()
	ok := l.sticky[uid]
	l.mu.Unlock()
	return ok
}

func (e *Engine) assignSlot(uid string) int {
	if e == nil || uid == "" {
		return -1
	}
	l := lifeFor(e)
	l.mu.Lock()
	idx := l.assign(uid)
	l.mu.Unlock()
	return idx
}

func (e *Engine) noteColdBoot(uid string, at time.Time) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	if _, ok := l.bootStart[uid]; !ok {
		l.bootStart[uid] = at
	}
	l.bootNoted[uid] = true
	l.mu.Unlock()
}

func (e *Engine) noteBootFailed(uid string) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	l.bootFailed[uid] = true
	l.bootNoted[uid] = true
	l.mu.Unlock()
}

func (e *Engine) bootFlags(uid string) (failed, noted, adopted bool) {
	if e == nil || uid == "" {
		return false, false, false
	}
	l := lifeFor(e)
	l.mu.Lock()
	failed, noted, adopted = l.bootFailed[uid], l.bootNoted[uid], l.adopted[uid]
	l.mu.Unlock()
	return failed, noted, adopted
}

func (e *Engine) markAdopted(uid string) {
	if e == nil || uid == "" {
		return
	}
	l := lifeFor(e)
	l.mu.Lock()
	l.adopted[uid] = true
	l.mu.Unlock()
}

type fairnessSnap struct {
	uid     string
	ns      string
	phase   corev1.PodPhase
	failing bool
	held    bool
	warm    bool
	agentOK bool
	machine bool
}

// SampleFairness accounts slot time, boot-to-adopt, and warm-cache hits
// up to e.now(). Scrapes and status reads both call it. A nil sink still
// advances the internal clock so a later sink does not recount old time.
func (e *Engine) SampleFairness() {
	if e == nil {
		return
	}
	now := e.now()
	e.mu.RLock()
	recs := make([]*podRecord, 0, len(e.pods))
	for _, rec := range e.pods {
		recs = append(recs, rec)
	}
	e.mu.RUnlock()

	snaps := make([]fairnessSnap, 0, len(recs))
	stage1 := 0
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		rec.mu.Lock()
		s := fairnessSnap{
			phase:   rec.phase,
			failing: rec.failing,
			warm:    rec.warmDir != "",
			agentOK: rec.agentOK,
			machine: rec.machine != nil,
		}
		if rec.pod != nil {
			s.uid = string(rec.pod.UID)
			s.ns = rec.pod.Namespace
		}
		rec.mu.Unlock()
		s.held = e.slotHeld(s.uid)
		if e.pullKindOf(s.uid) == pullActive && !s.held {
			stage1++
		}
		snaps = append(snaps, s)
	}

	var heldUIDs []string
	alloc := 0
	if e.slots != nil {
		heldUIDs = e.slots.UIDs()
		alloc = e.slots.Max()
	}

	l := lifeFor(e)
	l.mu.Lock()
	inUse := l.syncSlots(heldUIDs)
	var occupied []SlotOccupancy
	var boots []BootAdoptSample
	var lookups []string
	live := map[string]struct{}{}
	for _, s := range snaps {
		if s.uid == "" {
			continue
		}
		live[s.uid] = struct{}{}
		phase := ""
		slot := -1
		if s.held {
			phase = occupancyPhase(s)
			if idx, ok := l.slotIndex[s.uid]; ok {
				slot = idx
			}
		}
		next, deltas := advanceOcc(l.occ[s.uid], now, s.held && slot >= 0 && phase != "", s.ns, phase, slot)
		if next == nil {
			delete(l.occ, s.uid)
		} else {
			l.occ[s.uid] = next
		}
		occupied = append(occupied, deltas...)
		if s.phase == corev1.PodRunning && s.agentOK && s.machine {
			if start, ok := l.bootStart[s.uid]; ok && !l.bootDone[s.uid] {
				l.bootDone[s.uid] = true
				d := now.Sub(start)
				if d < 0 {
					d = 0
				}
				boots = append(boots, BootAdoptSample{Mode: "cold", Seconds: d.Seconds()})
			}
		}
		if s.warm && !l.warmNoted[s.uid] {
			l.warmNoted[s.uid] = true
			lookups = append(lookups, image.CacheHitWarm)
		}
	}
	for _, uid := range l.podUIDs() {
		if _, ok := live[uid]; ok {
			continue
		}
		if tr := l.occ[uid]; tr != nil {
			_, deltas := advanceOcc(tr, now, false, tr.ns, "", -1)
			occupied = append(occupied, deltas...)
		}
		l.forgetPod(uid)
	}
	l.mu.Unlock()

	fn := e.fairnessSink()
	if fn == nil {
		return
	}
	fn(FairnessUpdate{
		Allocatable:   float64(alloc),
		SlotInUse:     inUse,
		Stage1Pulling: float64(stage1),
		Occupied:      occupied,
		BootToAdopt:   boots,
		CacheLookups:  lookups,
	})
}

func occupancyPhase(s fairnessSnap) string {
	if !s.held {
		return ""
	}
	if s.failing || terminalPhase(s.phase) {
		return phaseTeardown
	}
	if s.phase == corev1.PodRunning && s.agentOK {
		return phaseWorkload
	}
	return phaseBoot
}

// advanceOcc adds the time since the previous sample to the previous
// phase. The first sample records a baseline and adds nothing. Releasing
// the slot emits the last interval and drops the track. A clock that has
// not moved adds nothing.
func advanceOcc(tr *occTrack, now time.Time, held bool, ns, phase string, slot int) (*occTrack, []SlotOccupancy) {
	if tr == nil || tr.since.IsZero() {
		if !held || phase == "" || slotLabel(slot) == "" {
			return nil, nil
		}
		return &occTrack{since: now, phase: phase, ns: ns, slot: slotLabel(slot)}, nil
	}
	var out []SlotOccupancy
	if now.After(tr.since) && tr.phase != "" && tr.slot != "" {
		sec := now.Sub(tr.since).Seconds()
		if sec > 0 {
			out = append(out, SlotOccupancy{Namespace: tr.ns, Slot: tr.slot, Phase: tr.phase, Seconds: sec})
		}
	}
	if !held || phase == "" || slotLabel(slot) == "" {
		return nil, out
	}
	since := now
	if !now.After(tr.since) && !now.Equal(tr.since) {
		since = tr.since
	}
	return &occTrack{since: since, phase: phase, ns: ns, slot: slotLabel(slot)}, out
}

func slotLabel(slot int) string {
	switch slot {
	case 0:
		return "0"
	case 1:
		return "1"
	default:
		return ""
	}
}

func (l *engineLife) assign(uid string) int {
	if uid == "" {
		return -1
	}
	if idx, ok := l.slotIndex[uid]; ok && idx >= 0 && idx < 2 && l.slotOwner[idx] == uid {
		return idx
	}
	for i := 0; i < 2; i++ {
		if l.slotOwner[i] == "" {
			l.slotOwner[i] = uid
			l.slotIndex[uid] = i
			return i
		}
	}
	return -1
}

func (l *engineLife) syncSlots(held []string) [2]float64 {
	live := map[string]struct{}{}
	for _, u := range held {
		if u != "" {
			live[u] = struct{}{}
		}
	}
	for uid, idx := range l.slotIndex {
		if _, ok := live[uid]; ok {
			continue
		}
		delete(l.slotIndex, uid)
		if idx >= 0 && idx < 2 && l.slotOwner[idx] == uid {
			l.slotOwner[idx] = ""
		}
	}
	for i := 0; i < 2; i++ {
		owner := l.slotOwner[i]
		if owner == "" {
			continue
		}
		if _, ok := live[owner]; !ok {
			l.slotOwner[i] = ""
			continue
		}
		if got, ok := l.slotIndex[owner]; !ok || got != i {
			l.slotOwner[i] = ""
		}
	}
	sorted := append([]string(nil), held...)
	sort.Strings(sorted)
	var inUse [2]float64
	for _, uid := range sorted {
		if uid == "" {
			continue
		}
		idx, ok := l.slotIndex[uid]
		if !ok || idx < 0 || idx >= 2 || l.slotOwner[idx] != uid {
			idx = -1
			for i := 0; i < 2; i++ {
				if l.slotOwner[i] == "" {
					idx = i
					l.slotOwner[i] = uid
					l.slotIndex[uid] = i
					break
				}
			}
		}
		if idx >= 0 && idx < 2 {
			inUse[idx] = 1
		}
	}
	return inUse
}

func (l *engineLife) podUIDs() []string {
	seen := map[string]struct{}{}
	add := func(uid string) {
		if uid != "" {
			seen[uid] = struct{}{}
		}
	}
	for uid := range l.pull {
		add(uid)
	}
	for uid := range l.occ {
		add(uid)
	}
	for uid := range l.bootStart {
		add(uid)
	}
	for uid := range l.sticky {
		add(uid)
	}
	for uid := range l.bootFailed {
		add(uid)
	}
	for uid := range l.warmNoted {
		add(uid)
	}
	for uid := range l.pending {
		add(uid)
	}
	for key := range l.emitted {
		if i := strings.IndexByte(key, 0); i > 0 {
			add(key[:i])
		}
	}
	out := make([]string, 0, len(seen))
	for uid := range seen {
		out = append(out, uid)
	}
	return out
}

func (l *engineLife) forgetPod(uid string) {
	delete(l.pull, uid)
	delete(l.sticky, uid)
	delete(l.bootStart, uid)
	delete(l.bootDone, uid)
	delete(l.bootFailed, uid)
	delete(l.bootNoted, uid)
	delete(l.adopted, uid)
	delete(l.warmNoted, uid)
	delete(l.pending, uid)
	delete(l.occ, uid)
	prefix := uid + "\x00"
	for key := range l.emitted {
		if strings.HasPrefix(key, prefix) {
			delete(l.emitted, key)
		}
	}
}
