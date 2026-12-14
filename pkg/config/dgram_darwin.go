//go:build darwin

package config

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// errDgramUnsupported is declared on darwin so tests can name it. The
// host reader does not return it: a failed sysctl read is fatal, because
// a jumbo MTU that cannot be checked would send EMSGSIZE at runtime.
var errDgramUnsupported = errors.New("net.local.dgram sysctls are not available on this OS")

func readHostDgramLimits() (maxdgram, recvspace int, err error) {
	maxd, err := unix.SysctlUint32("net.local.dgram.maxdgram")
	if err != nil {
		return 0, 0, fmt.Errorf("sysctl net.local.dgram.maxdgram: %w", err)
	}
	recv, err := unix.SysctlUint32("net.local.dgram.recvspace")
	if err != nil {
		return 0, 0, fmt.Errorf("sysctl net.local.dgram.recvspace: %w", err)
	}
	return int(maxd), int(recv), nil
}
