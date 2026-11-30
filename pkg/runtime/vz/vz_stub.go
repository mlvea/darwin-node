//go:build !darwin || !arm64

package vz

import (
	"context"
	"fmt"

	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/types"
)

// Runtime is a stub on non-Apple-Silicon platforms.
type Runtime struct {
	Opts      runtime.Options
	trace     *Trace
	traceErr  error
	userspace bool
}

func New(opts runtime.Options) *Runtime {
	r := &Runtime{Opts: opts}
	r.initTrace()
	return r
}

func (r *Runtime) Name() types.RuntimeName { return types.RuntimeVZ }

func (r *Runtime) Create(_ context.Context, spec types.VMSpec) (runtime.Machine, error) {
	if r.traceErr != nil {
		return nil, fmt.Errorf("vz trace: %w", r.traceErr)
	}
	r.bindTraceSecrets(spec.AgentToken)
	return nil, fmt.Errorf("vz runtime requires darwin/arm64")
}

// Available reports that this process cannot boot a Virtualization.framework VM.
func Available() error {
	return fmt.Errorf("vz runtime requires darwin/arm64")
}
