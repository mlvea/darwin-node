//go:build !linux && !darwin

package hwgate

import "errors"

// OpenGuestNIC is unavailable on this OS.
func OpenGuestNIC(iface string) (FrameDevice, error) {
	if iface == "" {
		return nil, errors.New("guest nic interface is empty")
	}
	return nil, errors.New("guest nic is not supported on this OS")
}
