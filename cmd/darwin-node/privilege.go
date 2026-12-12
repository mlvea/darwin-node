package main

import (
	"log/slog"
	"os"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// allowRoot is --allow-root. It is not a field of config.Config: that
// struct is shared with open changes, and the check is a process start
// gate rather than a workload setting.
var allowRoot bool

// euid is replaced by tests. Production reads the process effective uid.
var euid = os.Geteuid

func registerPrivilegeFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&allowRoot, "allow-root", false, "start even when the effective uid is 0 (break-glass; Virtualization state will not be in the _darwinnode keybag)")
}

func refusePrivilegedStart() error {
	err := dnconfig.RefuseRoot(euid(), allowRoot)
	if err != nil {
		slog.Error("refusing privileged start", "err", err, "euid", euid())
	}
	return err
}
