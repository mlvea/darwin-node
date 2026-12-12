package node

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ConditionVMSlotsHealthy is True while this node can take new macOS
	// pods. A version-skew cordon sets it False. It does not track a full
	// slot table; that stays on the extended resource and VMCapacity.
	ConditionVMSlotsHealthy corev1.NodeConditionType = "VMSlotsHealthy"
	// ReasonAllSlotsAvailable is VMSlotsHealthy when the node is not
	// cordoned for a supervisor version skew.
	ReasonAllSlotsAvailable = "AllSlotsAvailable"
	// ReasonSlotCordonedVersionSkew is VMSlotsHealthy while the existing
	// version-skew cordon is holding the node unschedulable. Booted VMs
	// are not preempted.
	ReasonSlotCordonedVersionSkew = "SlotCordonedVersionSkew"
)

func slotCondition(inv Inventory) (corev1.ConditionStatus, string, string) {
	if reason := strings.TrimSpace(inv.SlotCordonReason); reason != "" {
		return corev1.ConditionFalse, ReasonSlotCordonedVersionSkew, reason
	}
	return corev1.ConditionTrue, ReasonAllSlotsAvailable, "macOS VM slots are available"
}

// SlotCordonReason is the version-skew hold message while that cordon is
// active. An operator uncordon (yield) and a released hold return empty.
func (s *SkewCordon) SlotCordonReason() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holds > 0 && !s.yielded {
		if s.reason != "" {
			return s.reason
		}
		return "version skew cordon; booted VMs are left running"
	}
	return ""
}

// applyVMSlots writes VMSlotsHealthy from the cordon this Apply just
// published. LastTransitionTime stays put when the status does not change.
func applyVMSlots(n *corev1.Node, cordoned bool, reason string) {
	if n == nil {
		return
	}
	st := corev1.ConditionTrue
	rsn := ReasonAllSlotsAvailable
	msg := "macOS VM slots are available"
	if cordoned {
		st = corev1.ConditionFalse
		rsn = ReasonSlotCordonedVersionSkew
		msg = strings.TrimSpace(reason)
		if msg == "" {
			msg = "version skew cordon; booted VMs are left running"
		}
	}
	now := metav1.Now()
	for i := range n.Status.Conditions {
		if n.Status.Conditions[i].Type != ConditionVMSlotsHealthy {
			continue
		}
		prev := n.Status.Conditions[i]
		n.Status.Conditions[i].Status = st
		n.Status.Conditions[i].Reason = rsn
		n.Status.Conditions[i].Message = msg
		n.Status.Conditions[i].LastHeartbeatTime = now
		if prev.Status == st && !prev.LastTransitionTime.IsZero() {
			n.Status.Conditions[i].LastTransitionTime = prev.LastTransitionTime
		} else {
			n.Status.Conditions[i].LastTransitionTime = now
		}
		return
	}
	n.Status.Conditions = append(n.Status.Conditions, cond(ConditionVMSlotsHealthy, st, now, rsn, msg))
}
