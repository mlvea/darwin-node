package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/engine"
	"github.com/mlvea/darwin-node/pkg/node"
	rtfake "github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func TestAdmissionRejectsGuestMemoryAboveSlotCap(t *testing.T) {
	p := slotCapProvider(t)
	over := slotPod("over", "20Gi")
	err := p.CreatePod(context.Background(), over)
	if err == nil || !strings.Contains(err.Error(), "VMBudgetExceeded") || !strings.Contains(err.Error(), "18Gi") {
		t.Fatalf("CreatePod err = %v, want the 18Gi slot cap", err)
	}
	fit := slotPod("fit", "18Gi")
	if err := p.CreatePod(context.Background(), fit); err != nil {
		t.Fatal(err)
	}
}

func slotCapProvider(t *testing.T) *Provider {
	t.Helper()
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	cfg.Runtime = types.RuntimeFake
	cfg.AgentReadyTimeout = 5 * time.Second
	cfg.AllowNATWorkloads = true
	eng := engine.New(cfg, slots, rtfake.New(), sidecar.None{}, &warnLog{}, "10.0.0.8")
	t.Cleanup(func() { _ = eng.Close() })
	p := New(cfg, eng, node.Inventory{
		Host: node.Host{LogicalCPUs: 10, MemoryBytes: 48 << 30, DiskBytes: 200 << 30, Arch: "arm64"},
		Cfg:  cfg,
	}, &warnLog{})
	p.SetCredentialResolver(KubeResolver{Client: k8sfake.NewSimpleClientset()})
	return p
}

func slotPod(name, mem string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: k8stypes.UID("uid-" + name)},
		Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{
			Name:  "macos",
			Image: "local/macos:test",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse(mem),
			}},
		}}},
	}
}
