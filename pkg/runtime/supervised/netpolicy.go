package supervised

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"
)

// npState is the per-runtime snapshot cache and the set of machines
// that can take a push. It lives beside Runtime so the struct itself
// stays as it was.
type npState struct {
	mu    sync.Mutex
	byUID map[string]netpolicy.Snapshot
	byKey map[string]string
	live  map[string]*machine
	fail  func(string, error)
}

var npStates sync.Map // *Runtime -> *npState

func npOf(r *Runtime) *npState {
	if r == nil {
		return nil
	}
	if v, ok := npStates.Load(r); ok {
		return v.(*npState)
	}
	st := &npState{
		byUID: map[string]netpolicy.Snapshot{},
		byKey: map[string]string{},
		live:  map[string]*machine{},
	}
	actual, _ := npStates.LoadOrStore(r, st)
	return actual.(*npState)
}

// NetPolicyEnabled reports that this runtime can push snapshots.
// Wrappers forward it so the node agent can tell a supervised runtime
// from a fake or vz runtime.
func (r *Runtime) NetPolicyEnabled() bool { return r != nil }

// SetNetPolicyFailure records fn. Publish calls it when a live push
// fails, then returns nil so the compiler stream continues.
func (r *Runtime) SetNetPolicyFailure(fn func(string, error)) {
	st := npOf(r)
	if st == nil {
		return
	}
	st.mu.Lock()
	st.fail = fn
	st.mu.Unlock()
}

// Publish stores snap and pushes it to the live machine for that pod.
// A pod that is not running yet is pushed from adoptLive. Per-pod
// errors are reported through SetNetPolicyFailure and do not stop the
// caller.
func (r *Runtime) Publish(ctx context.Context, snap netpolicy.Snapshot) error {
	if r == nil {
		return nil
	}
	if err := snap.ValidateWire(); err != nil {
		slog.Warn("netpolicy snapshot rejected", "err", err, "pod", snap.Pod.Namespace+"/"+snap.Pod.Name)
		return nil
	}
	st := npOf(r)
	st.mu.Lock()
	st.byUID[snap.Pod.UID] = snap
	if snap.Pod.Namespace != "" && snap.Pod.Name != "" {
		st.byKey[snap.Pod.Namespace+"/"+snap.Pod.Name] = snap.Pod.UID
	}
	m := st.live[snap.Pod.UID]
	if m == nil && snap.Pod.UID == "" {
		if uid := st.byKey[snap.Pod.Namespace+"/"+snap.Pod.Name]; uid != "" {
			m = st.live[uid]
		}
	}
	fail := st.fail
	st.mu.Unlock()
	if m == nil {
		return nil
	}
	if err := m.pushSnapshot(ctx, snap); err != nil {
		if fail != nil {
			fail(snap.Pod.UID, err)
		}
		return nil
	}
	return nil
}

func (r *Runtime) trackNetPolicy(m *machine) {
	st := npOf(r)
	if st == nil || m == nil || m.id.UID == "" {
		return
	}
	st.mu.Lock()
	st.live[m.id.UID] = m
	st.mu.Unlock()
}

func (r *Runtime) untrackNetPolicy(m *machine) {
	st := npOf(r)
	if st == nil || m == nil {
		return
	}
	st.mu.Lock()
	if st.live[m.id.UID] == m {
		delete(st.live, m.id.UID)
	}
	st.mu.Unlock()
}

func (st *npState) snapshotFor(id types.MachineID) (netpolicy.Snapshot, bool) {
	if st == nil {
		return netpolicy.Snapshot{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if id.UID != "" {
		if snap, ok := st.byUID[id.UID]; ok {
			return snap, true
		}
	}
	if uid := st.byKey[id.Namespace+"/"+id.Name]; uid != "" {
		snap, ok := st.byUID[uid]
		return snap, ok
	}
	return netpolicy.Snapshot{}, false
}

func (m *machine) pushCached(ctx context.Context) error {
	if m == nil || m.rt == nil || !m.rt.UserspaceNetwork {
		return nil
	}
	snap, ok := npOf(m.rt).snapshotFor(m.id)
	if !ok {
		return nil
	}
	return m.pushSnapshot(ctx, snap)
}

func (m *machine) ctrl() *supervisor.Client {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil {
		return m.client
	}
	if m.sess != nil {
		return m.sess.Client()
	}
	return nil
}

func (m *machine) pushSnapshot(ctx context.Context, snap netpolicy.Snapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	c := m.ctrl()
	if c == nil {
		return errNoCtrl
	}
	_, err = c.PushNetPolicy(ctx, raw)
	return err
}

var errNoCtrl = errString("netpolicy: no control connection")

type errString string

func (e errString) Error() string { return string(e) }
