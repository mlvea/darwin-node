package node

import (
	"strings"
	"testing"

	"github.com/mlvea/darwin-node/pkg/config"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCapacityReflectsTwelveGiReservation(t *testing.T) {
	inv := Inventory{
		Host: Host{LogicalCPUs: 10, MemoryBytes: 48 << 30, DiskBytes: 500 << 30},
		Cfg:  config.Default(),
	}
	capList, alloc, err := Capacity(inv)
	if err != nil {
		t.Fatal(err)
	}
	gotCap := capList[corev1.ResourceMemory]
	gotAlloc := alloc[corev1.ResourceMemory]
	if gotCap.Cmp(resource.MustParse("48Gi")) != 0 {
		t.Fatalf("capacity memory %s, want 48Gi", gotCap.String())
	}
	if gotAlloc.Cmp(resource.MustParse("36Gi")) != 0 {
		t.Fatalf("allocatable memory %s, want 36Gi (48Gi minus the 12Gi reservation)", gotAlloc.String())
	}
}

func TestAdmitGuestMemorySlotCap(t *testing.T) {
	capQ := resource.MustParse("18Gi")
	ok := guestPod("18Gi")
	if err := RejectOverSlotCap(GuestMemory(ok), capQ); err != nil {
		t.Fatal(err)
	}
	over := guestPod("18Gi")
	q := over.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory]
	q.Add(resource.MustParse("1"))
	over.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = q
	err := RejectOverSlotCap(GuestMemory(over), capQ)
	if err == nil {
		t.Fatal("guest memory above 18Gi was admitted")
	}
	if !strings.Contains(err.Error(), "18Gi") {
		t.Fatalf("err %v", err)
	}
	// An empty request boots at the 4Gi default, which is under the cap.
	if err := RejectOverSlotCap(GuestMemory(guestPod("")), capQ); err != nil {
		t.Fatal(err)
	}
}

func guestPod(mem string) *corev1.Pod {
	req := corev1.ResourceList{}
	if mem != "" {
		req[corev1.ResourceMemory] = resource.MustParse(mem)
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "vm", Namespace: "default"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name:      "macos",
			Image:     "local/macos:test",
			Resources: corev1.ResourceRequirements{Requests: req},
		}}},
	}
}
