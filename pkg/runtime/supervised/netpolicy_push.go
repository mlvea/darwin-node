package supervised

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/supervisor"
)

// netPolicyPushAttempts bounds a generation correction. One stale reply
// or one generation-reuse rejection is enough to learn the floor. The
// extra attempts cover a floor that moves between those replies.
const netPolicyPushAttempts = 4

// pushSnapshot sends snap on the current control connection. When that
// connection has learned the supervisor's floor, the generation is raised
// above it so an agent restart does not leave the previous snapshot in
// place. The cached snapshot is not rewritten: the compiler's counter and
// the wire generation are different numbers.
//
// A supervisor rejection is returned as ErrNetPolicy. A dropped connection,
// timeout, or missing client is returned as-is so the engine can retry it.
func (m *machine) pushSnapshot(ctx context.Context, snap netpolicy.Snapshot) error {
	if m == nil {
		return errNoCtrl
	}
	m.npMu.Lock()
	defer m.npMu.Unlock()

	known, floorGen, floorHash := m.netPolicyFloor()
	var last error
	for attempt := 0; attempt < netPolicyPushAttempts; attempt++ {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		send := raiseNetPolicy(snap, known, floorGen, floorHash)
		raw, err := json.Marshal(send)
		if err != nil {
			return err
		}
		c := m.ctrl()
		if c == nil {
			return errNoCtrl
		}
		res, err := c.PushNetPolicy(ctx, raw)
		if err == nil {
			if res.Result == "stale" && res.Hash != send.Hash {
				known = true
				floorGen = res.Generation
				floorHash = res.Hash
				last = fmt.Errorf("%w: snapshot is behind supervisor generation %d", supervisor.ErrNetPolicy, res.Generation)
				continue
			}
			return nil
		}
		if supervisor.IsNetPolicyGenerationReuse(err) {
			known = true
			floorGen = send.Generation
			floorHash = ""
			last = err
			continue
		}
		return err
	}
	if last == nil {
		last = fmt.Errorf("%w: generation could not be raised above the supervisor floor", supervisor.ErrNetPolicy)
	}
	return last
}

func (m *machine) netPolicyFloor() (known bool, gen int64, hash string) {
	c := m.ctrl()
	if c == nil {
		return false, 0, ""
	}
	floor := c.AcceptedNetPolicy()
	return floor.Known, floor.Generation, floor.Hash
}

// raiseNetPolicy chooses the generation the supervisor will accept.
// An unknown floor is sent unchanged. The same hash reuses the floor
// generation so the reply is same-hash and no flow is torn down. A
// different hash at or below the floor is sent as floor+1. Generation
// is not part of the hash, so the body stays valid.
func raiseNetPolicy(snap netpolicy.Snapshot, known bool, floorGen int64, floorHash string) netpolicy.Snapshot {
	if !known || floorGen < 1 {
		return snap
	}
	if snap.Hash != "" && snap.Hash == floorHash {
		snap.Generation = floorGen
		return snap
	}
	if snap.Generation <= floorGen {
		snap.Generation = floorGen + 1
	}
	return snap
}

// ensureVMStopped stops the VM after a snapshot push failed. The push
// connection may already be gone, so the adopt session is tried first,
// then the start connection, then a fresh dial. A VM must not be left
// running with a snapshot the supervisor did not accept.
func (m *machine) ensureVMStopped() {
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m.mu.Lock()
	sess := m.sess
	client := m.client
	m.mu.Unlock()
	var sessClient *supervisor.Client
	if sess != nil {
		sessClient = sess.Client()
	}
	if stopVMClient(ctx, sessClient) {
		return
	}
	if client != sessClient && stopVMClient(ctx, client) {
		return
	}
	if m.rt == nil {
		return
	}
	c, err := m.rt.dialSlot(ctx, m.slot)
	if err != nil {
		return
	}
	_ = c.StopVM(ctx, 0)
	_ = c.Close()
}

func stopVMClient(ctx context.Context, c *supervisor.Client) bool {
	if c == nil {
		return false
	}
	return c.StopVM(ctx, 0) == nil
}
