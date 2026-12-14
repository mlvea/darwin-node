//go:build darwin && arm64

package vz

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
)

// userspaceGateways maps a machine to the gateway Start created. The
// machine struct is not given a new field for it.
var userspaceGateways sync.Map // *machine -> *netgw.Gateway

func (m *machine) startUserspace() error {
	if m.nic == nil || m.nic.host == nil {
		return fmt.Errorf("userspace gateway: file-handle nic is not attached")
	}
	mac, err := net.ParseMAC(m.spec.MAC)
	if err != nil || len(mac) != 6 {
		return fmt.Errorf("userspace gateway: guest mac %q", m.spec.MAC)
	}
	gw, err := netgw.Start(m.nic.host, netgw.Config{GuestMAC: mac, MTU: uint32(m.netMTU)})
	if err != nil {
		return err
	}
	userspaceGateways.Store(m, gw)
	m.gwClose = func() error {
		userspaceGateways.Delete(m)
		return gw.Close()
	}
	return nil
}

// ApplyNetPolicy installs snap on this machine's gateway. A NAT machine
// has no gateway and returns an error so the supervisor does not ack
// the push.
func (m *machine) ApplyNetPolicy(ctx context.Context, snap netpolicy.Snapshot) error {
	if m == nil {
		return fmt.Errorf("userspace gateway is not running")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	v, ok := userspaceGateways.Load(m)
	if !ok || v == nil {
		return fmt.Errorf("userspace gateway is not running")
	}
	return v.(*netgw.Gateway).ApplySnapshot(snap)
}

func (m *machine) stopUserspace() {
	if m == nil || m.gwClose == nil {
		return
	}
	_ = m.gwClose()
	m.gwClose = nil
}
