//go:build !darwin

package config

import "errors"

// errDgramUnsupported means this OS has no net.local.dgram sysctls.
// Linux CI skips the jumbo-frame refusal; the socketpair there is not
// the macOS PF_LOCAL datagram path that returns EMSGSIZE.
var errDgramUnsupported = errors.New("net.local.dgram sysctls are not available on this OS")

func readHostDgramLimits() (maxdgram, recvspace int, err error) {
	return 0, 0, errDgramUnsupported
}
