package node

import (
	"context"
	"testing"

	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestShapeLabelsFromHostAndSlotCap(t *testing.T) {
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	inv := healthyInv()
	inv.Slots = slots
	inv.Host.CPUModel = "Apple M4 Pro"
	inv.ShapeBrand = "Apple M4 Pro"
	inv.ShapeProductVersion = "26.0.1"
	inv.Cfg.MaxVMs = 2
	inv.Cfg.SlotMemoryCap = resource.MustParse("18Gi")

	n := &corev1.Node{}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		LabelOS:             "macos",
		LabelHostMacOSMajor: "26",
		LabelCPUModel:       "apple-m4-pro",
		LabelSlotCapacity:   "2",
		LabelSlotMemoryGiB:  "18",
	}
	for k, v := range want {
		if n.Labels[k] != v {
			t.Fatalf("label %s=%q, want %q (labels %+v)", k, n.Labels[k], v, n.Labels)
		}
	}
	if n.Labels[corev1.LabelOSStable] != "darwin" {
		t.Fatalf("kubernetes.io/os %q", n.Labels[corev1.LabelOSStable])
	}
	if n.Labels[types.LabelCPUModel] != "M4_Pro" {
		t.Fatalf("existing cpu label %q, want it kept as M4_Pro", n.Labels[types.LabelCPUModel])
	}
}

func TestShapeLabelsFollowConfiguredSlotAndOmitUnknown(t *testing.T) {
	slots, err := capacity.New(1)
	if err != nil {
		t.Fatal(err)
	}
	inv := healthyInv()
	inv.Slots = slots
	inv.Cfg.MaxVMs = 1
	inv.Cfg.SlotMemoryCap = resource.MustParse("16Gi")
	n := &corev1.Node{}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if n.Labels[LabelSlotCapacity] != "1" {
		t.Fatalf("slot-capacity %q", n.Labels[LabelSlotCapacity])
	}
	if n.Labels[LabelSlotMemoryGiB] != "16" {
		t.Fatalf("slot-memory-gib %q", n.Labels[LabelSlotMemoryGiB])
	}
	if n.Labels[LabelOS] != "macos" {
		t.Fatalf("os %q", n.Labels[LabelOS])
	}
	if _, ok := n.Labels[LabelCPUModel]; ok {
		t.Fatalf("cpu-model published without a brand: %q", n.Labels[LabelCPUModel])
	}
	if _, ok := n.Labels[LabelHostMacOSMajor]; ok {
		t.Fatalf("host-macos-major published without a product version: %q", n.Labels[LabelHostMacOSMajor])
	}
}

func TestNormalizeCPUModel(t *testing.T) {
	cases := map[string]string{
		"Apple M4 Pro":  "apple-m4-pro",
		"Apple M4 Max":  "apple-m4-max",
		"  Apple M2  ":  "apple-m2",
		"Apple M4 Pro!": "apple-m4-pro",
		"":              "",
	}
	for in, want := range cases {
		if got := NormalizeCPUModel(in); got != want {
			t.Fatalf("NormalizeCPUModel(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestMacOSMajor(t *testing.T) {
	if got := MacOSMajor("26.0.1"); got != "26" {
		t.Fatalf("major %q", got)
	}
	if got := MacOSMajor("macOS 15.2"); got != "15" {
		t.Fatalf("major %q", got)
	}
	if got := MacOSMajor(""); got != "" {
		t.Fatalf("major %q", got)
	}
}

// Default slot memory is the existing 18Gi cap when the quantity is unset.
func TestShapeLabelUsesDefaultSlotMemory(t *testing.T) {
	inv := healthyInv()
	inv.Cfg = config.Default()
	inv.Cfg.SlotMemoryCap = resource.Quantity{}
	n := &corev1.Node{}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if n.Labels[LabelSlotMemoryGiB] != "18" {
		t.Fatalf("slot-memory-gib %q, want default 18", n.Labels[LabelSlotMemoryGiB])
	}
	if n.Labels[LabelSlotCapacity] != "2" {
		t.Fatalf("slot-capacity %q", n.Labels[LabelSlotCapacity])
	}
}
