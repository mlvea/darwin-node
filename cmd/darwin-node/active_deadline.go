package main

import (
	"fmt"
	"time"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// maxActiveDeadlineFlag writes --max-active-deadline into the process
// ceiling. The value is not a field of config.Config. buildCommand calls
// MergeEnv first, so an omitted flag keeps DARWIN_NODE_MAX_ACTIVE_DEADLINE.
type maxActiveDeadlineFlag struct{}

func (maxActiveDeadlineFlag) String() string {
	return dnconfig.MaxActiveDeadline().String()
}

func (maxActiveDeadlineFlag) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("max-active-deadline: %w", err)
	}
	if d < 0 {
		return fmt.Errorf("max-active-deadline: negative duration %s", d)
	}
	dnconfig.SetMaxActiveDeadline(d)
	return nil
}

func (maxActiveDeadlineFlag) Type() string { return "duration" }

// registerActiveDeadlineFlags adds --max-active-deadline. Zero disables
// the ceiling. The default is 90m.
func registerActiveDeadlineFlags(cmd *cobra.Command) {
	cmd.Flags().Var(&maxActiveDeadlineFlag{}, "max-active-deadline",
		"ceiling for pod spec.activeDeadlineSeconds (default 90m; 0 disables). Overridden by an explicit flag after DARWIN_NODE_MAX_ACTIVE_DEADLINE")
}
