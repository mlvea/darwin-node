package simvz

import (
	"fmt"
	"net"
	"os"

	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
)

// GuestNIC is the guest end of a running simulator NIC. It speaks Ethernet
// on a dup of the socketpair. The caller closes the returned Guest; the
// machine keeps the original descriptor until Stop.
func GuestNIC(m runtime.Machine, mac net.HardwareAddr) (*netgw.Guest, error) {
	_, guest, err := nicFiles(m)
	if err != nil {
		return nil, err
	}
	return netgw.NewGuest(guest, mac)
}

// HostNIC is the supervisor end of a running simulator NIC. The caller
// must not close it. netgw.Start dups it.
func HostNIC(m runtime.Machine) (*os.File, error) {
	host, _, err := nicFiles(m)
	if err != nil {
		return nil, err
	}
	return host, nil
}

func nicFiles(m runtime.Machine) (host, guest *os.File, err error) {
	mm, ok := m.(*machine)
	if !ok || mm == nil {
		return nil, nil, fmt.Errorf("simvz: not a simulator machine")
	}
	host, guest = mm.NetworkFiles()
	if host == nil || guest == nil {
		return nil, nil, fmt.Errorf("simvz: nic is not open")
	}
	return host, guest, nil
}
