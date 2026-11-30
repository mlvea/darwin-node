package netpolicy

import "fmt"

// ValidateWire checks a snapshot that arrived on ctrl.sock. The hash has
// to match the canonical body, so a peer cannot advertise one policy and
// carry another. Generation starts at 1; 0 is the compiler's unsent value.
func (s Snapshot) ValidateWire() error {
	if s.Version != SchemaVersion {
		return fmt.Errorf("netpolicy: version %d", s.Version)
	}
	if s.Generation < 1 {
		return fmt.Errorf("netpolicy: generation %d", s.Generation)
	}
	if s.Pod.Namespace == "" || s.Pod.Name == "" {
		return fmt.Errorf("netpolicy: pod namespace and name are required")
	}
	switch s.Egress.Mode {
	case EgressAllowPublic, EgressDeny:
	default:
		return fmt.Errorf("netpolicy: egress mode %q", s.Egress.Mode)
	}
	if s.Hash == "" {
		return fmt.Errorf("netpolicy: hash is empty")
	}
	cp := s
	cp.SumHash()
	if cp.Hash != s.Hash {
		return fmt.Errorf("netpolicy: hash mismatch")
	}
	return nil
}
