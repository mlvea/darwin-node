package main

import (
	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// registerVMNetworkFlags adds --vm-network. buildCommand calls it after
// MergeEnv, so an explicit flag replaces DARWIN_NODE_VM_NETWORK.
func registerVMNetworkFlags(cmd *cobra.Command, v *dnconfig.VMNetwork) {
	cmd.Flags().StringVar(&v.Mode, "vm-network", v.Mode, "nat (default) or userspace; userspace runs the per-slot egress gateway inside the supervisor")
}
