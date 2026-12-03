package main

import (
	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// registerRolloutFlags adds the host-config fingerprint flags.
// buildCommand calls it after MergeEnv, so an explicit flag replaces
// the DARWIN_NODE_ROLLOUT_* variables.
func registerRolloutFlags(cmd *cobra.Command, r *dnconfig.Rollout) {
	f := cmd.Flags()
	f.StringVar(&r.Ring, "rollout-ring", r.Ring, "canary, early, or stable; empty leaves darwin.node/rollout-ring unset")
	f.DurationVar(&r.HostConfigInterval, "host-config-interval", r.HostConfigInterval, "how often to recompute the host-config fingerprint")
	f.StringSliceVar(&r.LaunchdPlists, "launchd-plist", r.LaunchdPlists, "launchd plist paths included in the host-config fingerprint (repeatable)")
	f.StringVar(&r.PfAnchor, "pf-anchor", r.PfAnchor, "pf anchor file included in the host-config fingerprint")
	f.StringVar(&r.SupervisorBinary, "supervisor-binary", r.SupervisorBinary, "on-disk supervisor binary; empty hashes the running binary when --vm-supervisor=on")
}
