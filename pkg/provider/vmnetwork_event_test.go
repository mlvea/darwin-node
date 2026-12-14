package provider

import (
	"context"
	"testing"

	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/engine"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/node"
	rtfake "github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func TestConfigureNodeWarnsDeprecatedNAT(t *testing.T) {
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = types.RuntimeFake
	cfg.NodeName = "mac-1"
	eng := engine.New(cfg, slots, rtfake.New(), sidecar.None{}, event.Nop{}, "10.0.0.8")
	p := New(cfg, eng, node.Inventory{
		Host: node.Host{LogicalCPUs: 8, MemoryBytes: 16 << 30, DiskBytes: 100 << 30, Arch: "arm64"},
		Cfg:  cfg,
	}, event.Nop{})
	cs := k8sfake.NewSimpleClientset()
	p.SetCredentialResolver(KubeResolver{Client: cs})
	ctx := config.WithVMNetwork(context.Background(), config.VMNetwork{Mode: config.VMNetworkNAT, MTU: config.DefaultNetMTU})
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "mac-1"}}
	if err := p.ConfigureNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	if err := p.ConfigureNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	evs, err := cs.CoreV1().Events(metav1.NamespaceDefault).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs.Items) != 1 {
		t.Fatalf("events %d", len(evs.Items))
	}
	ev := evs.Items[0]
	if ev.Type != corev1.EventTypeWarning || ev.Reason != event.ReasonVMNetworkNATDeprecated || ev.InvolvedObject.Kind != "Node" {
		t.Fatalf("event %+v", ev)
	}
	if ev.Message == "" {
		t.Fatal("empty message")
	}
}
