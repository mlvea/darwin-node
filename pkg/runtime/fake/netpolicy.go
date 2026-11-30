package fake

import (
	"context"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

type npRecord struct {
	mu    sync.Mutex
	snaps []netpolicy.Snapshot
}

var (
	npByMachine sync.Map // *machine -> *npRecord
	npFail      sync.Map // *Runtime -> error
)

// SetNetPolicyFail makes ApplyNetPolicy return err for machines of r.
// A nil err clears the failure.
func (r *Runtime) SetNetPolicyFail(err error) {
	if r == nil {
		return
	}
	if err == nil {
		npFail.Delete(r)
		return
	}
	npFail.Store(r, err)
}

// NetPolicyApplies returns the snapshots applied to the machine created
// for uid, in order. A replaced machine starts empty.
func (r *Runtime) NetPolicyApplies(uid string) []netpolicy.Snapshot {
	if r == nil {
		return nil
	}
	m := r.machineByUID(uid)
	if m == nil {
		return nil
	}
	v, ok := npByMachine.Load(m)
	if !ok {
		return nil
	}
	rec := v.(*npRecord)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	out := make([]netpolicy.Snapshot, len(rec.snaps))
	copy(out, rec.snaps)
	return out
}

// ApplyNetPolicy records snap. The supervisor calls this after it has
// accepted the generation.
func (m *machine) ApplyNetPolicy(ctx context.Context, snap netpolicy.Snapshot) error {
	if m == nil {
		return context.Canceled
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if m.rt != nil {
		if v, ok := npFail.Load(m.rt); ok {
			return v.(error)
		}
	}
	v, _ := npByMachine.LoadOrStore(m, &npRecord{})
	rec := v.(*npRecord)
	rec.mu.Lock()
	rec.snaps = append(rec.snaps, snap)
	rec.mu.Unlock()
	return nil
}
