//go:build darwin

package supervisor

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func hostBootTime() (int64, int32, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, 0, err
	}
	if tv == nil || tv.Sec <= 0 {
		return 0, 0, fmt.Errorf("kern.boottime is empty")
	}
	return tv.Sec, tv.Usec, nil
}
