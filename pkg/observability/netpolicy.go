package observability

import (
	"context"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

func (r *meteredRuntime) NetPolicyEnabled() bool {
	if r == nil || r.inner == nil {
		return false
	}
	inner, ok := r.inner.(interface{ NetPolicyEnabled() bool })
	return ok && inner != nil && inner.NetPolicyEnabled()
}

func (r *meteredRuntime) Publish(ctx context.Context, snap netpolicy.Snapshot) error {
	if r == nil || r.inner == nil {
		return nil
	}
	pub, ok := r.inner.(netpolicy.Publisher)
	if !ok || pub == nil {
		return nil
	}
	return pub.Publish(ctx, snap)
}

func (r *meteredRuntime) SetNetPolicyFailure(fn func(string, error)) {
	if r == nil || r.inner == nil {
		return
	}
	inner, ok := r.inner.(interface{ SetNetPolicyFailure(func(string, error)) })
	if !ok || inner == nil {
		return
	}
	inner.SetNetPolicyFailure(fn)
}
