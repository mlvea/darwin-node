//go:build linux

package supervisor

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
)

func hostBootTime() (int64, int32, error) {
	body, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	sec, err := parseBtime(body)
	if err != nil {
		return 0, 0, err
	}
	return sec, 0, nil
}

// parseBtime reads the btime line of /proc/stat. That is the kernel
// boot time in seconds since the epoch, the Linux stand-in for
// sysctl kern.boottime.
func parseBtime(stat []byte) (int64, error) {
	for _, line := range bytes.Split(stat, []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte("btime ")) {
			continue
		}
		fields := bytes.Fields(line)
		if len(fields) != 2 {
			return 0, fmt.Errorf("btime")
		}
		n, err := strconv.ParseInt(string(fields[1]), 10, 64)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("btime")
		}
		return n, nil
	}
	return 0, fmt.Errorf("btime missing")
}
