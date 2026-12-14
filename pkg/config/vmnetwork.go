package config

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	// VMNetworkNAT keeps VZNATNetworkDeviceAttachment. It is deprecated:
	// the attachment leaks vmenet interfaces and bootpd's lease pool
	// exhausts on per-pod MACs. Startup logs a warning.
	VMNetworkNAT = "nat"
	// VMNetworkUserspace terminates the slot socketpair inside the
	// supervisor. It is the default. The node agent must be running with
	// supervisors on, because the gateway cannot live in the
	// credential-holding process.
	VMNetworkUserspace = "userspace"

	// DefaultNetMTU is the file-handle NIC MTU. It matches the
	// Virtualization.framework default.
	DefaultNetMTU = 1500
	// MinNetMTU is the smallest MTU VZFileHandleNetworkDeviceAttachment
	// accepts on macOS 13 and newer.
	MinNetMTU = 1500
	// MaxNetMTU is the largest MTU this process will request. The
	// framework allows 65535; 32768 is the supported ceiling here.
	MaxNetMTU = 32768

	// EthernetHeaderBytes is the header the file-handle socketpair
	// carries in front of an MTU-sized payload. It matches the Ethernet
	// header pkg/supervisor/netgw writes. VLAN tags are not included;
	// those frames are dropped.
	EthernetHeaderBytes = 14
)

// NATDeprecationMessage is the startup warning for --vm-network=nat.
const NATDeprecationMessage = "--vm-network=nat is deprecated. VZNATNetworkDeviceAttachment leaks vmenet interfaces and bootpd's ~253-lease pool exhausts on per-pod MACs. userspace is the default and requires --vm-supervisor=on. Pass --vm-network=nat only to keep the deprecated attachment."

// VMNetwork selects the guest NIC. It is not a field of Config.
type VMNetwork struct {
	Mode string
	// MTU is the file-handle attachment MTU. Zero means DefaultNetMTU.
	MTU int
}

// DefaultVMNetwork is userspace with the standard Ethernet MTU.
func DefaultVMNetwork() VMNetwork {
	return VMNetwork{Mode: VMNetworkUserspace, MTU: DefaultNetMTU}
}

// MergeEnv overlays DARWIN_NODE_VM_NETWORK and DARWIN_NODE_VM_NET_MTU.
// An empty variable leaves the current value. It does not validate.
func (v *VMNetwork) MergeEnv() error {
	if v == nil {
		return fmt.Errorf("nil vm network")
	}
	if s := os.Getenv("DARWIN_NODE_VM_NETWORK"); s != "" {
		v.Mode = s
	}
	if s := strings.TrimSpace(os.Getenv("DARWIN_NODE_VM_NET_MTU")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return fmt.Errorf("DARWIN_NODE_VM_NET_MTU: %w", err)
		}
		v.MTU = n
	}
	return nil
}

// Normalize lowercases Mode and fills an empty mode with userspace.
// A zero MTU becomes DefaultNetMTU.
func (v *VMNetwork) Normalize() {
	if v == nil {
		return
	}
	v.Mode = strings.ToLower(strings.TrimSpace(v.Mode))
	if v.Mode == "" {
		v.Mode = VMNetworkUserspace
	}
	if v.MTU == 0 {
		v.MTU = DefaultNetMTU
	}
}

// Validate checks the mode. Userspace egress is parsed inside the
// supervisor, so the agent role can select it only when supervisors are on.
func (v *VMNetwork) Validate(sup Supervisor) error {
	return CheckStartup(v, sup)
}

// Userspace reports whether the slot gateway should run.
func (v VMNetwork) Userspace() bool {
	return strings.EqualFold(strings.TrimSpace(v.Mode), VMNetworkUserspace)
}

// NAT reports whether the deprecated VZNATNetworkDeviceAttachment is selected.
func (v VMNetwork) NAT() bool {
	return strings.EqualFold(strings.TrimSpace(v.Mode), VMNetworkNAT)
}

// FrameBytes is the datagram size of one Ethernet frame at this MTU.
func (v VMNetwork) FrameBytes() int {
	mtu := v.MTU
	if mtu == 0 {
		mtu = DefaultNetMTU
	}
	return mtu + EthernetHeaderBytes
}

type vmNetworkCtxKey struct{}

// WithVMNetwork returns a context carrying v.
func WithVMNetwork(ctx context.Context, v VMNetwork) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, vmNetworkCtxKey{}, v)
}

// VMNetworkFrom returns the network mode on ctx, or the default
// (userspace) when the context does not carry one.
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
