package engine

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/supervisor"

	corev1 "k8s.io/api/core/v1"
)

// ReasonHostRebooted is the pod reason when the persistent started
// ledger names a different host boot than the one Recover is running in.
// RestartPolicy Never stays Failed with this reason. Always and
// OnFailure keep the node-restart credit and boot again.
const ReasonHostRebooted = "HostRebooted"

const hostRebootMessage = "host rebooted while the pod was running; the workload was not started again"

// rebootState is per engine so Engine does not grow a field. changed
// is the set Recover must fail without dialing. same and unknown keep
// today's supervisor dial.
type rebootState struct {
	mu      sync.Mutex
	changed map[string]struct{}
	same    int
	unknown int
}

// rebootStates lives for the process, same as the skew bridge map.
var rebootStates sync.Map

func (e *Engine) rebootState() *rebootState {
	if e == nil {
		return &rebootState{changed: map[string]struct{}{}}
	}
	if v, ok := rebootStates.Load(e); ok {
		return v.(*rebootState)
	}
	st := &rebootState{changed: map[string]struct{}{}}
	actual, _ := rebootStates.LoadOrStore(e, st)
	return actual.(*rebootState)
}

// installHostReboot records the host boot when a workload reaches
// Running, and makes Recover fail pods whose ledger is from another boot
// before any supervisor dial.
func (e *Engine) installHostReboot() {
	if e == nil {
		return
	}
	if e.events != nil {
		e.events = &hostBootEvents{e: e, next: e.events}
	}
	if e.rt != nil {
		e.rt = &hostBootRuntime{Runtime: e.rt, e: e}
	}
}

// installedRecorder is the recorder passed to New. installHostReboot wraps
// it; tests that type-assert the concrete recorder unwrap here.
func installedRecorder(e *Engine) event.Recorder {
	if e == nil {
		return nil
	}
	if h, ok := e.events.(*hostBootEvents); ok && h != nil {
		return h.next
	}
	return e.events
}

type hostBootEvents struct {
	e    *Engine
	next event.Recorder
}

func (h *hostBootEvents) Normal(ctx context.Context, reason, message string) {
	if h != nil && h.e != nil && reason == event.ReasonStarted {
		h.e.recordRunningHostBoots()
	}
	if h != nil && h.next != nil {
		h.next.Normal(ctx, reason, message)
	}
}

func (h *hostBootEvents) Warn(ctx context.Context, reason, message string) {
	if h != nil && h.next != nil {
		h.next.Warn(ctx, reason, message)
	}
}

type hostBootRuntime struct {
	runtime.Runtime
	e *Engine
}

// SetSkewControl forwards the version-skew hook. The engine type-asserts
// the runtime it was given, which is this wrapper after installHostReboot.
func (h *hostBootRuntime) SetSkewControl(c supervisor.SkewControl) {
	if h == nil || h.Runtime == nil {
		return
	}
	setter, ok := h.Runtime.(interface{ SetSkewControl(supervisor.SkewControl) })
	if !ok || setter == nil {
		return
	}
	setter.SetSkewControl(c)
}

// Recover classifies started ledgers, then adopts only supervisors from
// this host boot. A pod recorded on another boot is not dialed and does
// not wait out the supervisor dead-man.
func (h *hostBootRuntime) Recover(ctx context.Context, pods []supervisor.PodPresence) ([]runtime.Machine, error) {
	if h == nil || h.e == nil {
		return nil, nil
	}
	h.e.classifyHostBoots()
	if h.e.hostRebootSkipsDial() {
		slog.Info("host reboot: not dialing supervisors")
		return nil, nil
	}
	inner, ok := h.Runtime.(supervisorRecoverer)
	if !ok || inner == nil {
		return nil, nil
	}
	return inner.Recover(supervisor.WithRebootedPods(ctx, h.e.rebootedUIDs()), pods)
}

func (e *Engine) classifyHostBoots() {
	st := e.rebootState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.changed = map[string]struct{}{}
	st.same = 0
	st.unknown = 0
	if e == nil || e.cfg.CacheDir == "" {
		return
	}
	cur, err := supervisor.CurrentHostBoot()
	curOK := err == nil && cur.Recorded()
	podsDir := filepath.Join(e.cfg.CacheDir, "pods")
	fi, err := os.Lstat(podsDir)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return
	}
	ents, err := os.ReadDir(podsDir)
	if err != nil {
		return
	}
	for _, ent := range ents {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "darwin-warm-") {
			continue
		}
		led, err := supervisor.ReadStartedLedger(filepath.Join(podsDir, name))
		if err != nil || !led.Recorded() || !curOK || (led.PodUID != "" && led.PodUID != name) {
			st.unknown++
			continue
		}
		if led.Differs(cur) {
			st.changed[name] = struct{}{}
			continue
		}
		st.same++
	}
}

// hostRebootSkipsDial is true only when every pod directory carries a
// boot identity from another host boot. One legacy ledger, or one
// ledger from this boot, keeps the dial.
func (e *Engine) hostRebootSkipsDial() bool {
	st := e.rebootState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.changed) > 0 && st.same == 0 && st.unknown == 0
}

func (e *Engine) rebootedUIDs() []string {
	st := e.rebootState()
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]string, 0, len(st.changed))
	for uid := range st.changed {
		out = append(out, uid)
	}
	return out
}

// hostRebootSettlement is the Never-policy failure for a pod whose
// ledger does not match this boot. Other restart policies do not call
// it; they take the existing restart credit.
func (e *Engine) hostRebootSettlement(uid string) (reason, message string, ok bool) {
	if e == nil || uid == "" {
		return "", "", false
	}
	st := e.rebootState()
	st.mu.Lock()
	_, changed := st.changed[uid]
	st.mu.Unlock()
	if !changed {
		return "", "", false
	}
	return ReasonHostRebooted, hostRebootMessage, true
}

// startedLedgerWrite writes <cache>/pods/<uid>/started. The start
// goroutine calls it after the pod is already Running. Tests hold the
// write open: CreateTemp's .started-* is the directory entry macOS
// TempDir RemoveAll reports as "directory not empty".
var startedLedgerWrite = supervisor.WriteStartedLedger

// recordRunningHostBoots writes the current host boot into each Running
// pod's started ledger. The file outlives /var/run, so the next process
// can tell a host reboot from a supervisor socket that is briefly down.
func (e *Engine) recordRunningHostBoots() {
	if e == nil || e.cfg.CacheDir == "" {
		return
	}
	boot, err := supervisor.CurrentHostBoot()
	if err != nil || !boot.Recorded() {
		return
	}
	e.mu.RLock()
	recs := make([]*podRecord, 0, len(e.pods))
	for _, rec := range e.pods {
		recs = append(recs, rec)
	}
	e.mu.RUnlock()
	// Hold the directory lock across the phase check and the write.
	// Delete sets a terminal phase before it removes the directory, then
	// takes this same lock. A check outside the lock lets the write
	// MkdirAll a pod Delete has already removed, so Close still sees the
	// directory and TempDir RemoveAll returns "directory not empty".
	e.podDirMu.Lock()
	defer e.podDirMu.Unlock()
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		rec.mu.Lock()
		uid := ""
		running := false
		if rec.pod != nil {
			uid = string(rec.pod.UID)
			running = rec.phase == corev1.PodRunning
		}
		rec.mu.Unlock()
		if !running || uid == "" {
			continue
		}
		dir := filepath.Join(e.cfg.CacheDir, "pods", uid)
		led := supervisor.StartedLedger{PodUID: uid, HostBoot: boot}
		if err := startedLedgerWrite(dir, led); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			slog.Warn("host boot ledger", "uid", uid, "err", err)
		}
	}
}
