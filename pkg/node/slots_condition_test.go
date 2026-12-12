package node

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestVMSlotsHealthyAlongsideExistingConditions(t *testing.T) {
	n := &corev1.Node{}
	if err := Apply(context.Background(), n, healthyInv()); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []corev1.NodeConditionType{
		corev1.NodeReady,
		corev1.NodeMemoryPressure,
		corev1.NodeDiskPressure,
		ConditionVMSlotsHealthy,
	} {
		c, ok := conditionByType(n.Status.Conditions, typ)
		if !ok {
			t.Fatalf("missing condition %s", typ)
		}
		if typ == ConditionVMSlotsHealthy {
			if c.Status != corev1.ConditionTrue || c.Reason != ReasonAllSlotsAvailable {
				t.Fatalf("VMSlotsHealthy %+v", c)
			}
		}
	}
}

func TestVMSlotsHealthyFollowsVersionSkewCordon(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	s := &SkewCordon{}
	p.SetSkewCordon(s)
	const reason = "supervisor wire major 2; node-agent wire major 1; VM left running"
	s.Hold(false, reason)

	n := p.nodeSnapshot()
	c, ok := conditionByType(n.Status.Conditions, ConditionVMSlotsHealthy)
	if !ok || c.Status != corev1.ConditionFalse || c.Reason != ReasonSlotCordonedVersionSkew || !strings.Contains(c.Message, "wire major 2") {
		t.Fatalf("cordoned VMSlotsHealthy %+v", c)
	}
	if _, ok := conditionByType(n.Status.Conditions, corev1.NodeReady); !ok {
		t.Fatal("Ready was dropped")
	}

	if !s.Release() {
		t.Fatal("release")
	}
	cleared := p.nodeSnapshot()
	c, ok = conditionByType(cleared.Status.Conditions, ConditionVMSlotsHealthy)
	if !ok || c.Status != corev1.ConditionTrue || c.Reason != ReasonAllSlotsAvailable {
		t.Fatalf("cleared VMSlotsHealthy %+v", c)
	}
	if _, ok := conditionByType(cleared.Status.Conditions, ConditionSupervisorSkew); ok {
		t.Fatal("skew condition survived release")
	}
}
