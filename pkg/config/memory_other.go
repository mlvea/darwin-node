//go:build !darwin

package config

func readHWMemsize() (uint64, error) {
	return 0, errPhysicalMemoryUnavailable
}
