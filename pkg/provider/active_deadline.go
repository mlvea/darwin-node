package provider

import (
	"context"

	corev1 "k8s.io/api/core/v1"
)

// noteActiveDeadline tells the engine to emit ActiveDeadlineDefaulted or
// ActiveDeadlineClamped before CreatePod boots anything. The pod object is
// not modified. The node ceiling still applies when this process is the
// only admission check.
func (p *Provider) noteActiveDeadline(ctx context.Context, pod *corev1.Pod) {
	if p == nil || p.engine == nil || pod == nil {
		return
	}
	p.engine.AnnounceActiveDeadline(ctx, pod)
}
