package main

import (
	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// registerVMNetworkFlags adds --vm-network. buildCommand calls it after
// MergeEnv, so an explicit flag replaces DARWIN_NODE_VM_NETWORK.
func registerVMNetworkFlags(cmd *cobra.Command, v *dnconfig.VMNetwork) {
	cmd.Flags().StringVar(&v.Mode, "vm-network", v.Mode, "userspace (default) or nat; nat is deprecated and logs a warning. userspace runs the per-slot egress gateway inside the supervisor and requires --vm-supervisor=on")
	cmd.Flags().IntVar(&v.MTU, "vm-net-mtu", v.MTU, "file-handle NIC MTU for userspace (default 1500, max 32768). The guest MTU must match. Frames are MTU+14 and must fit net.local.dgram.maxdgram and net.local.dgram.recvspace")
}
