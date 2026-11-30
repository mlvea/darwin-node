package netgw

import (
	"fmt"
	"net"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

// Proto is the transport a dial is asking for.
type Proto uint8

const (
	// ProtoTCP is a TCP dial.
	ProtoTCP Proto = iota
	// ProtoUDP is a UDP dial.
	ProtoUDP
)

// Policy is the dial-time gate. Hard denies (loopback, the unspecified
// range, host addresses, the synthetic gateway) are not lifted by the
// allow list. The allow list lifts only the default-deny private,
// link-local, and multicast ranges.
type Policy struct {
	mu      sync.RWMutex
	gateway net.IP
	allow   []net.IPNet
	hosts   []net.IP
	// snap, when set, is the dial decision. Allow CIDRs stay recorded
	// but do not apply until the snapshot is cleared.
	snap *netpolicy.Snapshot
}

// NewPolicy returns a gate with the built-in denies and no allow CIDRs.
// Host addresses are added with SetHostIPs. The gateway defaults to GatewayIP.
func NewPolicy() *Policy {
	return &Policy{gateway: append(net.IP(nil), GatewayIP...)}
}

// SetGateway records the synthetic gateway address.
func (p *Policy) SetGateway(ip net.IP) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gateway = canon(ip)
}

// SetHostIPs replaces the host-address block list. These addresses are
// refused on every port, including when an allow CIDR would otherwise
// cover them.
func (p *Policy) SetHostIPs(ips []net.IP) {
	if p == nil {
		return
	}
	out := make([]net.IP, 0, len(ips))
	seen := map[string]struct{}{}
	for _, ip := range ips {
		c := canon(ip)
		if c == nil {
			continue
		}
		if _, ok := seen[string(c)]; ok {
			continue
		}
		seen[string(c)] = struct{}{}
		out = append(out, c)
	}
	p.mu.Lock()
	p.hosts = out
	p.mu.Unlock()
}

// SetAllow replaces the allow CIDRs. An entry lifts invariant 4 for
// addresses it contains. It does not lift invariant 3.
func (p *Policy) SetAllow(cidrs []string) error {
	if p == nil {
		return fmt.Errorf("nil policy")
	}
	nets := make([]net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return fmt.Errorf("allow cidr %q: %w", c, err)
		}
		nets = append(nets, *n)
	}
	p.mu.Lock()
	p.allow = nets
	p.mu.Unlock()
	return nil
}

// installSnapshot makes snap the dial decision. The caller holds the
// gateway admission lock when a live gateway is being updated.
func (p *Policy) installSnapshot(snap netpolicy.Snapshot) {
	if p == nil {
		return
	}
	cp := snap
	p.mu.Lock()
	p.snap = &cp
	p.mu.Unlock()
}

func (p *Policy) snapshot() (netpolicy.Snapshot, bool) {
	if p == nil {
		return netpolicy.Snapshot{}, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.snap == nil {
		return netpolicy.Snapshot{}, false
	}
	return *p.snap, true
}

// HardDenied reports a destination that no snapshot rule can lift:
// loopback, the unspecified range, a host interface address, or the
// synthetic gateway.
func (p *Policy) HardDenied(ip net.IP) bool {
	if p == nil {
		return true
	}
	ip = canon(ip)
	if ip == nil {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return hardBlocked(ip, p.gateway, p.hosts)
}

// Allow reports whether a dial to ip:port may open a host socket.
func (p *Policy) Allow(ip net.IP, port int, proto Proto) bool {
	if p == nil {
		return false
	}
	ip = canon(ip)
	if ip == nil || port < 0 || port > 65535 {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if hardBlocked(ip, p.gateway, p.hosts) {
		return gatewayException(ip, p.gateway, port, proto)
	}
	if p.snap != nil {
		return netpolicy.AllowGuest(*p.snap, ip.String(), int32(port), protoName(proto))
	}
	for i := range p.allow {
		if p.allow[i].Contains(ip) {
			return true
		}
	}
	return !defaultDeny(ip)
}

// AnswerAllowed reports whether an upstream DNS answer may be returned
// to the guest. A name that resolves to a blocked address is refused.
// With a snapshot installed this is AllowAnswer, which does not treat
// port 0 as a dial. Hard denies still win.
func (p *Policy) AnswerAllowed(ip net.IP) bool {
	if p == nil {
		return false
	}
	ip = canon(ip)
	if ip == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if hardBlocked(ip, p.gateway, p.hosts) {
		return false
	}
	if p.snap != nil {
		return netpolicy.AllowAnswer(*p.snap, ip.String())
	}
	for i := range p.allow {
		if p.allow[i].Contains(ip) {
			return true
		}
	}
	return !defaultDeny(ip)
}

// ClusterAnswer reports whether a *.svc.cluster.local table entry may be
// published. Private service VIPs are published. Loopback, host addresses,
// and the gateway are not: those stay a hard deny even if a later snapshot
// writes them into the table.
func (p *Policy) ClusterAnswer(ip net.IP) bool {
	if p == nil {
		return false
	}
	ip = canon(ip)
	if ip == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return !hardBlocked(ip, p.gateway, p.hosts)
}

func gatewayException(ip, gateway net.IP, port int, proto Proto) bool {
	if gateway == nil || !ip.Equal(gateway) {
		return false
	}
	if port == dnsPort && (proto == ProtoTCP || proto == ProtoUDP) {
		return true
	}
	return port == dhcpServerPort && proto == ProtoUDP
}

func hardBlocked(ip, gateway net.IP, hosts []net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 127 || v4[0] == 0 {
			return true
		}
	}
	if ip.Equal(net.IPv6loopback) || ip.Equal(net.IPv6unspecified) {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	for _, h := range hosts {
		if ip.Equal(h) {
			return true
		}
	}
	return gateway != nil && ip.Equal(gateway)
}

func defaultDeny(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 10:
			return true
		case v4[0] == 172 && v4[1]&0xf0 == 16:
			return true
		case v4[0] == 192 && v4[1] == 168:
			return true
		case v4[0] == 100 && v4[1]&0xc0 == 64:
			return true
		case v4[0] == 169 && v4[1] == 254:
			return true
		case v4[0]&0xf0 == 224:
			return true
		case v4[0] == 255 && v4[1] == 255 && v4[2] == 255 && v4[3] == 255:
			return true
		}
		return false
	}
	if len(ip) != net.IPv6len {
		return true
	}
	if ip[0] == 0xff {
		return true
	}
	// fe80::/10
	if ip[0] == 0xfe && ip[1]&0xc0 == 0x80 {
		return true
	}
	return false
}

// canon returns a 4-byte IPv4 address, including IPv4-mapped IPv6, or a
// 16-byte IPv6 address. Mapped addresses take the IPv4 path so a guest
// cannot reach 127.0.0.1 by spelling it as ::ffff:127.0.0.1.
func canon(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return append(net.IP(nil), v4...)
	}
	v6 := ip.To16()
	if v6 == nil {
		return nil
	}
	return append(net.IP(nil), v6...)
}

// HostIPs lists unicast addresses currently assigned to host interfaces.
// The gateway blocks every one of them, on every port.
func HostIPs() ([]net.IP, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []net.IP
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if c := canon(ip); c != nil {
				out = append(out, c)
			}
		}
	}
	return out, nil
}
