package engine

import (
	"context"

	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

// netPolicyRuntime is the supervised adapter, or a wrapper that forwards
// to it. NetPolicyEnabled is false on fake and vz.
type netPolicyRuntime interface {
	netpolicy.Publisher
	NetPolicyEnabled() bool
	SetNetPolicyFailure(func(string, error))
}

// NetPolicyPublisher is the ctrl.sock publisher for this engine. It is
// nil when the runtime does not supervise userspace gateways.
func (e *Engine) NetPolicyPublisher() netpolicy.Publisher {
	rt, ok := e.netPolicyRuntime()
	if !ok {
		return nil
	}
	return rt
}

// InstallNetPolicyFailure wires a live push failure to pod teardown.
// Start and adopt report their own errors and do not use this callback.
func (e *Engine) InstallNetPolicyFailure() {
	rt, ok := e.netPolicyRuntime()
	if !ok {
		return
	}
	rt.SetNetPolicyFailure(func(uid string, err error) {
		e.failNetPolicyUID(uid, err)
	})
}

// WarnNetPolicyRBAC records one warning when list/watch is forbidden.
// The compiler is not started. Gateways stay on the default deny.
func (e *Engine) WarnNetPolicyRBAC(err error) {
	if e == nil || e.events == nil || err == nil {
		return
	}
	e.events.Warn(context.Background(), event.ReasonNetPolicyRBAC, err.Error())
}

func (e *Engine) netPolicyRuntime() (netPolicyRuntime, bool) {
	if e == nil || e.rt == nil {
		return nil, false
	}
	rt, ok := e.rt.(netPolicyRuntime)
	if !ok || rt == nil || !rt.NetPolicyEnabled() {
		return nil, false
	}
	return rt, true
}

func (e *Engine) failNetPolicyUID(uid string, err error) {
	if e == nil || uid == "" || err == nil {
		return
	}
	e.mu.Lock()
	var rec *podRecord
	for _, r := range e.pods {
		r.mu.Lock()
		match := r.pod != nil && string(r.pod.UID) == uid
		r.mu.Unlock()
		if match {
			rec = r
			break
		}
	}
	e.mu.Unlock()
	if rec == nil {
		return
	}
	e.fail(rec, err)
}

func (h *hostBootRuntime) NetPolicyEnabled() bool {
	if h == nil || h.Runtime == nil {
		return false
	}
	inner, ok := h.Runtime.(interface{ NetPolicyEnabled() bool })
	return ok && inner != nil && inner.NetPolicyEnabled()
}

func (h *hostBootRuntime) Publish(ctx context.Context, snap netpolicy.Snapshot) error {
	if h == nil || h.Runtime == nil {
		return nil
	}
	pub, ok := h.Runtime.(netpolicy.Publisher)
	if !ok || pub == nil {
		return nil
	}
	return pub.Publish(ctx, snap)
}

func (h *hostBootRuntime) SetNetPolicyFailure(fn func(string, error)) {
	if h == nil || h.Runtime == nil {
		return
	}
	inner, ok := h.Runtime.(interface{ SetNetPolicyFailure(func(string, error)) })
	if !ok || inner == nil {
		return
	}
	inner.SetNetPolicyFailure(fn)
}
