package runtime

import (
	"context"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

// NetPolicyApplier is the optional surface a userspace-gateway machine
// implements. The supervisor pushes one snapshot at a time. A machine
// that does not implement it cannot enforce a snapshot, and the push
// is rejected instead of being acknowledged.
type NetPolicyApplier interface {
	ApplyNetPolicy(ctx context.Context, snap netpolicy.Snapshot) error
}
