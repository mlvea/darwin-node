package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/engine"
	"github.com/mlvea/darwin-node/pkg/netpolicy"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// startNetPolicy runs the snapshot compiler when the node is in userspace
// mode and list/watch is allowed. NAT mode does nothing. A forbidden
// probe logs once and leaves every gateway on the default deny. The
// returned function waits until the compiler and the forwarder stop.
func startNetPolicy(ctx context.Context, cfg dnconfig.Config, k8s kubernetes.Interface, eng *engine.Engine) func() {
	noop := func() {}
	if !dnconfig.VMNetworkFrom(ctx).Userspace() {
		return noop
	}
	if k8s == nil {
		slog.Warn("netpolicy: no cluster client; userspace gateways stay default-deny")
		return noop
	}
	if err := probeNetPolicyRBAC(ctx, k8s); err != nil {
		slog.Warn("netpolicy list/watch is forbidden; userspace gateways stay default-deny", "err", err)
		if eng != nil {
			eng.WarnNetPolicyRBAC(err)
		}
		return noop
	}
	if eng == nil {
		slog.Warn("netpolicy: no engine; userspace gateways stay default-deny")
		return noop
	}
	pub := eng.NetPolicyPublisher()
	if pub == nil {
		slog.Warn("netpolicy: runtime cannot push snapshots; userspace gateways stay default-deny")
		return noop
	}
	eng.InstallNetPolicyFailure()
	src := netpolicy.NewInformerSource(k8s, cfg.Resync)
	comp := netpolicy.NewCompiler(src, netpolicy.Options{
		NodeName: cfg.NodeName,
		OnError: func(err error) {
			slog.Warn("netpolicy compile", "err", err)
		},
	})
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		comp.Run(runCtx)
	}()
	go func() {
		defer wg.Done()
		if err := netpolicy.Forward(runCtx, comp.Snapshots(), pub); err != nil && runCtx.Err() == nil {
			slog.Warn("netpolicy forward stopped", "err", err)
		}
	}()
	return func() {
		cancel()
		wg.Wait()
	}
}

// probeNetPolicyRBAC lists the objects the compiler watches. Forbidden
// and Unauthorized skip the compiler. Any other error is logged and the
// compiler still starts; a later informer failure stays fail-safe.
func probeNetPolicyRBAC(ctx context.Context, k8s kubernetes.Interface) error {
	if k8s == nil {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	opts := metav1.ListOptions{Limit: 1}
	checks := []struct {
		name string
		fn   func() error
	}{
		{"pods", func() error { _, err := k8s.CoreV1().Pods(metav1.NamespaceAll).List(pctx, opts); return err }},
		{"namespaces", func() error { _, err := k8s.CoreV1().Namespaces().List(pctx, opts); return err }},
		{"services", func() error { _, err := k8s.CoreV1().Services(metav1.NamespaceAll).List(pctx, opts); return err }},
		{"nodes", func() error { _, err := k8s.CoreV1().Nodes().List(pctx, opts); return err }},
		{"endpointslices", func() error {
			_, err := k8s.DiscoveryV1().EndpointSlices(metav1.NamespaceAll).List(pctx, opts)
			return err
		}},
		{"networkpolicies", func() error {
			_, err := k8s.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(pctx, opts)
			return err
		}},
	}
	for _, check := range checks {
		err := check.fn()
		if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
			return err
		}
		if err != nil {
			slog.Warn("netpolicy rbac probe", "resource", check.name, "err", err)
		}
	}
	return nil
}
