//go:build darwin

package node

import "golang.org/x/sys/unix"

func readCPUBrand() (string, error) {
	return unix.Sysctl("machdep.cpu.brand_string")
}

func readProductVersion() (string, error) {
	return unix.Sysctl("kern.osproductversion")
}

func readVMPressureLevel() (int, error) {
	v, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return 0, err
	}
	return int(v), nil
}
