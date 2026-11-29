package main

import (
	"fmt"
	"strings"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/resource"
)

// registerHardwareFlags adds the Mac Mini memory budget and the VZ trace
// recorder. buildCommand calls it after MergeEnv, so an omitted flag keeps
// the environment value.
func registerHardwareFlags(cmd *cobra.Command, cfg *dnconfig.Config) {
	f := cmd.Flags()
	f.Var(positiveQuantity{q: &cfg.SlotMemoryCap}, "slot-memory-cap", "maximum guest RAM for one VM (default 18Gi); reserved memory + 2*cap must fit in physical RAM")
	f.StringVar(&cfg.VZTraceOut, "vz-trace-out", cfg.VZTraceOut, "JSONL path for Virtualization.framework transitions (mode 0600); empty disables the recorder")
}

// positiveQuantity is a Kubernetes quantity that must be greater than zero.
type positiveQuantity struct{ q *resource.Quantity }

func (v positiveQuantity) String() string {
	if v.q == nil || v.q.IsZero() {
		return "0"
	}
	return v.q.String()
}

func (v positiveQuantity) Set(s string) error {
	q, err := resource.ParseQuantity(strings.TrimSpace(s))
	if err != nil {
		return err
	}
	if q.Sign() <= 0 {
		return fmt.Errorf("quantity must be positive, got %q", s)
	}
	*v.q = q
	return nil
}

func (v positiveQuantity) Type() string { return "quantity" }
