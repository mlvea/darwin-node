package config

import (
	"context"
	"fmt"
	"os"
	"strings"
)

const (
	// VMNetworkNAT keeps VZNATNetworkDeviceAttachment. It is the default
	// until the userspace gateway has been checked on a Mac Mini.
	VMNetworkNAT = "nat"
	// VMNetworkUserspace terminates the slot socketpair inside the
	// supervisor. The node agent must be running with supervisors on,
	// because the gateway cannot live in the credential-holding process.
	VMNetworkUserspace = "userspace"
)

// VMNetwork selects the guest NIC. It is not a field of Config.
type VMNetwork struct {
	Mode string
}

// DefaultVMNetwork is NAT.
func DefaultVMNetwork() VMNetwork {
	return VMNetwork{Mode: VMNetworkNAT}
}

// MergeEnv overlays DARWIN_NODE_VM_NETWORK. An empty variable leaves the
// current value. It does not validate.
func (v *VMNetwork) MergeEnv() error {
	if v == nil {
		return fmt.Errorf("nil vm network")
	}
	if s := os.Getenv("DARWIN_NODE_VM_NETWORK"); s != "" {
		v.Mode = s
	}
	return nil
}

// Normalize lowercases Mode and fills an empty value with NAT.
func (v *VMNetwork) Normalize() {
	if v == nil {
		return
	}
	v.Mode = strings.ToLower(strings.TrimSpace(v.Mode))
	if v.Mode == "" {
		v.Mode = VMNetworkNAT
	}
}

// Validate checks the mode. Userspace egress is parsed inside the
// supervisor, so the agent role can select it only when supervisors are on.
func (v *VMNetwork) Validate(sup Supervisor) error {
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

// Userspace reports whether the slot gateway should run.
func (v VMNetwork) Userspace() bool {
	return strings.EqualFold(strings.TrimSpace(v.Mode), VMNetworkUserspace)
}

type vmNetworkCtxKey struct{}

// WithVMNetwork returns a context carrying v.
func WithVMNetwork(ctx context.Context, v VMNetwork) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, vmNetworkCtxKey{}, v)
}

// VMNetworkFrom returns the network mode on ctx, or NAT when the context
// does not carry one.
func VMNetworkFrom(ctx context.Context) VMNetwork {
	if ctx == nil {
		return DefaultVMNetwork()
	}
	v, ok := ctx.Value(vmNetworkCtxKey{}).(VMNetwork)
	if !ok {
		return DefaultVMNetwork()
	}
	return v
}
