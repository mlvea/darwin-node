//go:build darwin && hwgate

package engine

import "testing"

// TestHW_PodLifecycleConditions is the real Virtualization.framework pass.
// Linux and ordinary macOS CI run the fake-runtime tests instead.
func TestHW_PodLifecycleConditions(t *testing.T) {
	t.Skip("hardware-pending: publish darwin.node conditions and boot-to-adopt on a real Virtualization.framework VM")
}
