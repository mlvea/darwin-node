//go:build !linux && !darwin

package supervisor

import "fmt"

func hostBootTime() (int64, int32, error) {
	return 0, 0, fmt.Errorf("kern.boottime is not available")
}
