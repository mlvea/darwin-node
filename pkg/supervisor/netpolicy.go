package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime"
)

// MaxNetPolicyBytes is the largest snapshot a peer may push. The
// check runs before JSON decode. The frame limit is still 1 MiB.
const MaxNetPolicyBytes = 256 << 10

// NetPolicyResult is the supervisor's view of one push.
type NetPolicyResult struct {
	// Result is "applied", "same-hash", or "stale".
	Result     string
	Generation int64
	Hash       string
}

// DecodeNetPolicy strictly decodes one snapshot. Oversize input is
// rejected before parse. Unknown fields, missing required keys, a bad
// hash, and trailing bytes are errors. The function does not panic.
func DecodeNetPolicy(raw []byte) (netpolicy.Snapshot, error) {
	if len(raw) > MaxNetPolicyBytes {
		return netpolicy.Snapshot{}, fmt.Errorf("%w: snapshot is %d bytes", ErrNetPolicy, len(raw))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var snap netpolicy.Snapshot
	if err := dec.Decode(&snap); err != nil {
		return netpolicy.Snapshot{}, fmt.Errorf("%w: %v", ErrNetPolicy, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			err = errors.New("trailing data")
		}
		return netpolicy.Snapshot{}, fmt.Errorf("%w: %v", ErrNetPolicy, err)
	}
	if err := requireNetPolicyKeys(raw); err != nil {
		return netpolicy.Snapshot{}, err
	}
	if err := snap.ValidateWire(); err != nil {
		return netpolicy.Snapshot{}, fmt.Errorf("%w: %v", ErrNetPolicy, err)
	}
	return snap, nil
}

func requireNetPolicyKeys(raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("%w: %v", ErrNetPolicy, err)
	}
	required := []string{
		"version",
		"generation",
		"hash",
		"pod",
		"cluster_dns_records",
		"service_vip_map",
		"pod_egress_allow",
		"denied_cidrs",
	}
	for _, key := range required {
		if _, ok := obj[key]; !ok {
			return fmt.Errorf("%w: missing %s", ErrNetPolicy, key)
		}
	}
	return nil
}

// PushNetPolicy sends snap to the supervisor. A peer that did not
// advertise CapNetPolicy fails closed here, before any write.
func (c *Client) PushNetPolicy(ctx context.Context, raw []byte) (NetPolicyResult, error) {
	if c == nil || !c.Handshake().Allows(CapNetPolicy) {
		return NetPolicyResult{}, ErrNetPolicyUnsupported
	}
	if _, err := DecodeNetPolicy(raw); err != nil {
		return NetPolicyResult{}, err
	}
	resp, err := c.call(ctx, message{Op: opPushNetPolicy, NetPolicy: raw})
	if err != nil {
		return NetPolicyResult{}, err
	}
	out := NetPolicyResult{
		Result:     resp.NPResult,
		Generation: resp.NPGeneration,
		Hash:       resp.NPHash,
	}
	c.noteNetPolicyFloor(out.Generation, out.Hash)
	return out, nil
}

// NetPolicyAccepts is how many push_net_policy calls this process
// answered with ok, including stale and same-hash no-ops.
func (s *Server) NetPolicyAccepts() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.npAccepts
}

// NetPolicyApplies is how many snapshots were handed to the VM.
func (s *Server) NetPolicyApplies() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.npApplies
}

func (s *Server) handleNetPolicy(ctx context.Context, req message) (message, error) {
	if len(req.NetPolicy) > MaxNetPolicyBytes {
		return errMsg(codeNetPolicy, fmt.Sprintf("snapshot is %d bytes", len(req.NetPolicy))), nil
	}
	snap, err := DecodeNetPolicy(req.NetPolicy)
	if err != nil {
		return errMsg(codeNetPolicy, err.Error()), nil
	}
	// npMu is taken before s.mu everywhere, including stopVM, so two
	// pushes cannot pass each other and a stop cannot reset the floor
	// in the middle of an apply.
	s.npMu.Lock()
	defer s.npMu.Unlock()
	s.mu.Lock()
	vm := s.vm
	gen := s.npGen
	hash := s.npHash
	s.mu.Unlock()
	if vm == nil {
		return errMsg(codeNoVM, "no vm"), nil
	}
	if snap.Generation < gen {
		s.noteNetPolicyAccept()
		return netPolicyOK("stale", gen, hash), nil
	}
	if snap.Generation == gen && snap.Hash == hash {
		s.noteNetPolicyAccept()
		return netPolicyOK("same-hash", gen, hash), nil
	}
	if snap.Generation == gen && snap.Hash != hash {
		return errMsg(codeNetPolicy, netPolicyGenerationReuse), nil
	}
	applier, ok := vm.(runtime.NetPolicyApplier)
	if !ok {
		return errMsg(codeNetPolicy, "runtime cannot apply netpolicy"), nil
	}
	if err := applier.ApplyNetPolicy(ctx, snap); err != nil {
		return errMsg(codeNetPolicy, err.Error()), nil
	}
	s.mu.Lock()
	if s.vm != vm {
		s.mu.Unlock()
		return errMsg(codeNoVM, "vm stopped during netpolicy"), nil
	}
	s.npGen = snap.Generation
	s.npHash = snap.Hash
	s.npAccepts++
	s.npApplies++
	s.mu.Unlock()
	return netPolicyOK("applied", snap.Generation, snap.Hash), nil
}

func (s *Server) noteNetPolicyAccept() {
	s.mu.Lock()
	s.npAccepts++
	s.mu.Unlock()
}

func netPolicyOK(result string, gen int64, hash string) message {
	return message{
		OK:           true,
		NPResult:     result,
		NPGeneration: gen,
		NPHash:       hash,
	}
}

// clearNetPolicyLocked resets the generation floor. The caller holds
// both npMu and s.mu. A new VM's generation 1 must apply.
func (s *Server) clearNetPolicyLocked() {
	s.npGen = 0
	s.npHash = ""
}
