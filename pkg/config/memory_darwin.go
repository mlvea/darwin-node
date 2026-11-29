//go:build darwin

package config

import "golang.org/x/sys/unix"

// readHWMemsize reads hw.memsize, the physical RAM in bytes.
func readHWMemsize() (uint64, error) {
	return unix.SysctlUint64("hw.memsize")
}
