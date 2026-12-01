package simvz

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
)

// simGateways maps a machine to the gateway Start created. The machine
// struct is not given a new field for it.
var simGateways sync.Map // *machine -> *netgw.Gateway

// SetUserspaceGateway starts the per-slot egress gateway on the NIC
// socketpair when a VM starts. The default is off, which leaves the
// datagram pair unread, the same as the hardware runtime's NAT path
// from the simulator's point of view. The node agent must not call this
// on a runtime it uses in-process: guest Ethernet is parsed only in the
// supervisor.
func (r *Runtime) SetUserspaceGateway(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.userspace = on
	r.mu.Unlock()
}

func (m *machine) startUserspace() error {
	if m == nil || m.rt == nil {
		return nil
	}
	m.rt.mu.Lock()
	on := m.rt.userspace
	dialer := m.rt.usDial
	m.rt.mu.Unlock()
	if !on {
		return nil
	}
	host, _ := m.NetworkFiles()
	if host == nil {
		return fmt.Errorf("userspace gateway: nic is not open")
	}
	mac, err := net.ParseMAC(m.mac)
	if err != nil || len(mac) != 6 {
		return fmt.Errorf("userspace gateway: guest mac %q", m.mac)
	}
	gw, err := netgw.Start(host, netgw.Config{GuestMAC: mac, Dialer: dialer})
	if err != nil {
		return err
	}
	simGateways.Store(m, gw)
	return nil
}

func (m *machine) stopUserspace() {
	if m == nil {
		return
	}
	v, ok := simGateways.LoadAndDelete(m)
	if !ok || v == nil {
		return
	}
	_ = v.(*netgw.Gateway).Close()
}

// ApplyNetPolicy installs snap on this machine's gateway. A machine
// whose gateway is not running returns an error so the supervisor does
// not ack the push.
func (m *machine) ApplyNetPolicy(ctx context.Context, snap netpolicy.Snapshot) error {
	if m == nil {
		return fmt.Errorf("userspace gateway is not running")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	v, ok := simGateways.Load(m)
	if !ok || v == nil {
		return fmt.Errorf("userspace gateway is not running")
	}
	return v.(*netgw.Gateway).ApplySnapshot(snap)
}

var _ runtime.NetPolicyApplier = (*machine)(nil)
