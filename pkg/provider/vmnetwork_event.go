package provider

import (
	"context"
	"fmt"
	"time"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// noteDeprecatedNAT records one Warning on the Node when this process
// is still using VZNATNetworkDeviceAttachment. The process log is
// written from the command hook; this is the API event.
func (p *Provider) noteDeprecatedNAT(ctx context.Context, n *corev1.Node) {
	if p == nil || n == nil || !dnconfig.VMNetworkFrom(ctx).NAT() {
		return
	}
	p.natOnce.Do(func() {
		p.emitNodeWarning(ctx, n, event.ReasonVMNetworkNATDeprecated, dnconfig.NATDeprecationMessage)
	})
}

func (p *Provider) emitNodeWarning(ctx context.Context, n *corev1.Node, reason, message string) {
	client := p.kubeClient()
	if client == nil || n == nil {
		return
	}
	now := time.Now()
	ev := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      eventName(n.Name, now),
			Namespace: metav1.NamespaceDefault,
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:       "Node",
			Name:       n.Name,
			UID:        n.UID,
			APIVersion: "v1",
		},
		Reason:              reason,
		Message:             message,
		Type:                corev1.EventTypeWarning,
		Source:              corev1.EventSource{Component: ComponentName, Host: p.cfg.NodeName},
		FirstTimestamp:      metav1.NewTime(now),
		LastTimestamp:       metav1.NewTime(now),
		EventTime:           metav1.NewMicroTime(now),
		Count:               1,
		ReportingController: ComponentName,
		ReportingInstance:   p.cfg.NodeName,
		Action:              reason,
	}
	parent := ctx
	if parent == nil {
		parent = context.Background()
	}
	ectx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	if _, err := client.CoreV1().Events(metav1.NamespaceDefault).Create(ectx, ev, metav1.CreateOptions{}); err != nil && p.events != nil {
		p.events.Warn(ctx, reason, fmt.Sprintf("kubernetes event: %v", err))
	}
}
