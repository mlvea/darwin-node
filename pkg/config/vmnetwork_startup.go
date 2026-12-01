package config

import "fmt"

// CheckStartup is the process-start check for --vm-network.
//
// Userspace egress is parsed inside the per-VM supervisor. The agent
// role can select it only when supervisors are on. The supervisor role
// accepts the flag on its own, with --vm-supervisor left off. NAT has
// no supervisor requirement. An unknown mode fails.
//
// --network-mode (nat, bridged, disabled) is a different switch. The
// userspace path attaches a file-handle NIC and does not consult it, so
// this check does not reject a combination of the two. A fake runtime
// inside the supervisor is how tests drive the control socket; the
// supervisor process accepts --vm-network=userspace in that case too.
func CheckStartup(v *VMNetwork, sup Supervisor) error {
	if v == nil {
		return fmt.Errorf("nil vm network")
	}
	v.Normalize()
	switch v.Mode {
	case VMNetworkNAT, VMNetworkUserspace:
	default:
		return fmt.Errorf("vm network must be nat or userspace, got %q", v.Mode)
	}
	if v.Userspace() && sup.Role != RoleSupervisor && !sup.Enabled() {
		return fmt.Errorf("--vm-network=userspace requires --vm-supervisor=on")
	}
	return nil
}
