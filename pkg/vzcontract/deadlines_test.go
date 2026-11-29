package vzcontract

import (
	"testing"
	"time"
)

func TestDefaultPhaseDeadlines(t *testing.T) {
	d := DefaultPhaseDeadlines()
	if d.ControlPlane != 5*time.Second {
		t.Fatalf("control plane %s, want 5s", d.ControlPlane)
	}
	if d.ColdBoot != 90*time.Second {
		t.Fatalf("cold boot %s, want 90s", d.ColdBoot)
	}
	if d.StopVM != 15*time.Second {
		t.Fatalf("stop %s, want 15s", d.StopVM)
	}
}
