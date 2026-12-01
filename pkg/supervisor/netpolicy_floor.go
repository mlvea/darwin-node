package supervisor

import (
	"errors"
	"strings"
)

// Hello reports for the generation the gateway has already accepted.
// These are not handshake fields, so wire_minor stays 0. A supervisor
// that omits netpolicy_result is not reporting a floor.
const (
	netPolicyResultFloor     = "floor"
	netPolicyResultNone      = "none"
	netPolicyGenerationReuse = "generation reused with a different hash"
)

// NetPolicyFloor is the generation a supervisor has accepted, as reported
// on hello or on a later successful push. Known is false when the hello
// did not carry netpolicy_result. Generation 0 with Known means the
// capability is advertised and no snapshot has been accepted yet.
type NetPolicyFloor struct {
	Known      bool
	Generation int64
	Hash       string
}

// AcceptedNetPolicy is the floor learned from this connection. It moves
// forward when a push is accepted. A rejection does not change it.
func (c *Client) AcceptedNetPolicy() NetPolicyFloor {
	if c == nil {
		return NetPolicyFloor{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return NetPolicyFloor{
		Known:      c.npFloorKnown,
		Generation: c.npFloorGen,
		Hash:       c.npFloorHash,
	}
}

func (c *Client) noteNetPolicyFloorFromHello(hello message) {
	switch hello.NPResult {
	case netPolicyResultFloor, netPolicyResultNone:
		c.noteNetPolicyFloor(hello.NPGeneration, hello.NPHash)
	}
}

// noteNetPolicyFloor records gen when it is not behind the floor this
// client already learned. An empty hash does not wipe a hash already
// stored for the same generation.
func (c *Client) noteNetPolicyFloor(gen int64, hash string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.npFloorKnown && gen < c.npFloorGen {
		return
	}
	if c.npFloorKnown && gen == c.npFloorGen {
		if hash != "" {
			c.npFloorHash = hash
		}
		return
	}
	c.npFloorKnown = true
	c.npFloorGen = gen
	c.npFloorHash = hash
}

// IsNetPolicyGenerationReuse reports the supervisor's refusal to apply a
// different snapshot at a generation it has already accepted. The floor
// does not move. Callers that learn the floor from this error treat the
// rejected generation as that floor.
func IsNetPolicyGenerationReuse(err error) bool {
	if err == nil || !errors.Is(err, ErrNetPolicy) {
		return false
	}
	return strings.Contains(err.Error(), netPolicyGenerationReuse)
}

// stampNetPolicyFloor adds the accepted generation to a hello. It is
// omitted when netpolicy is not advertised, and when HideNetPolicyFloor
// was set before Serve. npMu is taken before mu, matching handleNetPolicy.
func (s *Server) stampNetPolicyFloor(msg *message) {
	if s == nil || msg == nil {
		return
	}
	s.npMu.Lock()
	s.mu.Lock()
	hide := s.hideFloor
	caps := defaultCapabilities()
	if s.capSet {
		caps = append([]string(nil), s.capList...)
	}
	gen, hash := s.npGen, s.npHash
	s.mu.Unlock()
	s.npMu.Unlock()
	if hide || !capabilityListed(caps, CapNetPolicy) {
		return
	}
	if gen <= 0 {
		msg.NPResult = netPolicyResultNone
		return
	}
	msg.NPResult = netPolicyResultFloor
	msg.NPGeneration = gen
	msg.NPHash = hash
}

func capabilityListed(caps []string, name string) bool {
	for _, c := range caps {
		if c == name {
			return true
		}
	}
	return false
}

// consumeDropPush reports whether this push_net_policy should close the
// connection instead of being answered. The count is snapshotted in prepare.
func (s *Server) consumeDropPush() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropPush <= 0 {
		return false
	}
	s.dropPush--
	return true
}
