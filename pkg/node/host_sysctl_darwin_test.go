//go:build darwin

package node

import (
	"strings"
	"testing"
)

// TestDarwinHostSysctl reads the sysctls the scheduling contract publishes.
// A failure here means the names drifted. Virtualization.framework is not
// involved; this runs on a Mac, including CI's macOS runner.
func TestDarwinHostSysctl(t *testing.T) {
	brand, err := readCPUBrand()
	if err != nil || strings.TrimSpace(brand) == "" {
		t.Fatalf("hardware-pending: machdep.cpu.brand_string: %q (%v)", brand, err)
	}
	if NormalizeCPUModel(brand) == "" {
		t.Fatalf("brand %q normalized empty", brand)
	}
	ver, err := readProductVersion()
	if err != nil || MacOSMajor(ver) == "" {
		t.Fatalf("hardware-pending: kern.osproductversion: %q (%v)", ver, err)
	}
	level, err := readVMPressureLevel()
	if err != nil {
		t.Fatalf("hardware-pending: kern.memorystatus_vm_pressure_level: %v", err)
	}
	switch level {
	case vmPressureNormal, vmPressureWarn, vmPressureCritical:
	default:
		t.Fatalf("kern.memorystatus_vm_pressure_level=%d, want 1, 2, or 4", level)
	}
}
