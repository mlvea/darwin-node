//go:build !darwin

package node

import "fmt"

func readCPUBrand() (string, error) {
	return "", fmt.Errorf("machdep.cpu.brand_string is darwin-only")
}

func readProductVersion() (string, error) {
	return "", fmt.Errorf("kern.osproductversion is darwin-only")
}

func readVMPressureLevel() (int, error) {
	return 0, fmt.Errorf("kern.memorystatus_vm_pressure_level is darwin-only")
}
