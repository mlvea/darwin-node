package node

import (
	"fmt"

	"github.com/mlvea/darwin-node/pkg/config"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// defaultGuestMemory is the RAM a VM receives when container 0 does
	// not request memory. It matches engine.VMResources.
	defaultGuestMemory int64 = 4 << 30
	// minGuestMemory is the floor engine.VMResources applies.
	minGuestMemory int64 = 512 << 20
)

// SlotMemoryCap is the configured per-slot guest RAM cap. An unset
// quantity uses the 18Gi default.
func SlotMemoryCap(cfg config.Config) resource.Quantity {
	if cfg.SlotMemoryCap.IsZero() {
		return *resource.NewQuantity(config.DefaultSlotMemoryCapBytes, resource.BinarySI)
	}
	return cfg.SlotMemoryCap.DeepCopy()
}

// GuestMemory is the RAM the VM will be given: container 0's memory
// request, or 4Gi when that request is empty, and at least 512Mi.
// Sidecar requests share that one guest; they do not add host RAM.
func GuestMemory(pod *corev1.Pod) resource.Quantity {
	mem := *resource.NewQuantity(defaultGuestMemory, resource.BinarySI)
	if pod != nil && len(pod.Spec.Containers) > 0 {
		req := pod.Spec.Containers[0].Resources.Requests
		if req != nil {
			if q, ok := req[corev1.ResourceMemory]; ok && !q.IsZero() {
				mem = q.DeepCopy()
			}
		}
	}
	min := *resource.NewQuantity(minGuestMemory, resource.BinarySI)
	if mem.Cmp(min) < 0 {
		return min
	}
	return mem
}

// RejectOverSlotCap rejects a guest allocation above the per-slot cap.
func RejectOverSlotCap(guest, cap resource.Quantity) error {
	if cap.IsZero() {
		cap = *resource.NewQuantity(config.DefaultSlotMemoryCapBytes, resource.BinarySI)
	}
	if guest.Cmp(cap) > 0 {
		return fmt.Errorf("requested guest memory %s exceeds the per-slot cap %s", guest.String(), cap.String())
	}
	return nil
}
