//go:build darwin && arm64

package vz

import (
	"fmt"
	"net"

	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
)

func (m *machine) startUserspace() error {
	if m.nic == nil || m.nic.host == nil {
		return fmt.Errorf("userspace gateway: file-handle nic is not attached")
	}
	mac, err := net.ParseMAC(m.spec.MAC)
	if err != nil || len(mac) != 6 {
		return fmt.Errorf("userspace gateway: guest mac %q", m.spec.MAC)
	}
	gw, err := netgw.Start(m.nic.host, netgw.Config{GuestMAC: mac})
	if err != nil {
		return err
	}
	m.gwClose = gw.Close
	return nil
}

func (m *machine) stopUserspace() {
	if m == nil || m.gwClose == nil {
		return
	}
	_ = m.gwClose()
	m.gwClose = nil
}
