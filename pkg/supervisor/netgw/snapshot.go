package netgw

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// dialPlan is one guest dial after policy and, when the destination is a
// service VIP, after translation to a listed backend.
type dialPlan struct {
	id         uint64
	network    string
	addr       string
	guestIP    net.IP
	guestPort  int
	dialIP     net.IP
	dialPort   int
	proto      Proto
	translated bool
	ctx        context.Context
	cancel     context.CancelFunc
	host       net.Conn
	release    func()
}

type flowTable struct {
	next uint64
	m    map[uint64]*dialPlan
}

// ApplySnapshot installs snap as the dial policy and the cluster DNS
// table. The two swaps run under the admission lock, then any tracked
// flow the new snapshot disallows is cancelled. Hard denies are applied
// inside Policy and are not lifted by snap. A nil gateway is an error.
func (g *Gateway) ApplySnapshot(snap netpolicy.Snapshot) error {
	if g == nil {
		return errNilGateway
	}
	dns := map[string]net.IP{}
	for _, rec := range snap.ClusterDNS {
		ip := net.ParseIP(rec.ClusterIP)
		if ip == nil || rec.Name == "" {
			continue
		}
		dns[rec.Name] = ip
	}
	g.adm.Lock()
	defer g.adm.Unlock()
	if g.policy != nil {
		g.policy.installSnapshot(snap)
	}
	if g.cluster != nil {
		g.cluster.Replace(dns)
	}
	g.sweepLocked()
	return nil
}

var errNilGateway = errors.New("netpolicy: nil gateway")

func (g *Gateway) admit(id stack.TransportEndpointID, proto Proto) (dialPlan, bool) {
	g.adm.Lock()
	defer g.adm.Unlock()
	plan, ok := g.planLocked(id, proto)
	if !ok {
		return dialPlan{}, false
	}
	if g.flows == nil {
		g.flows = &flowTable{}
	}
	if g.flows.m == nil {
		g.flows.m = map[uint64]*dialPlan{}
	}
	g.flows.next++
	plan.id = g.flows.next
	plan.ctx, plan.cancel = context.WithCancel(g.ctx)
	stored := plan
	g.flows.m[plan.id] = &stored
	fid := plan.id
	cancel := plan.cancel
	var once sync.Once
	plan.release = func() {
		once.Do(func() {
			cancel()
			g.adm.Lock()
			if g.flows != nil {
				delete(g.flows.m, fid)
			}
			g.adm.Unlock()
		})
	}
	return plan, true
}

func (g *Gateway) planLocked(id stack.TransportEndpointID, proto Proto) (dialPlan, bool) {
	ip := canon(addrIP(id.LocalAddress))
	port := int(id.LocalPort)
	if ip == nil || g.policy == nil || !g.policy.Allow(ip, port, proto) {
		return dialPlan{}, false
	}
	dstIP, dstPort := ip, port
	translated := false
	if snap, ok := g.policy.snapshot(); ok {
		if matchVIP(snap, ip, port, proto) {
			bIP, bPort, ok := chooseBackend(g.policy, snap, ip, port, proto)
			if !ok {
				return dialPlan{}, false
			}
			dstIP, dstPort = bIP, bPort
			translated = true
		}
	}
	network := "tcp4"
	if proto == ProtoUDP {
		network = "udp4"
	}
	return dialPlan{
		network:    network,
		addr:       net.JoinHostPort(dstIP.String(), strconv.Itoa(dstPort)),
		guestIP:    append(net.IP(nil), ip...),
		guestPort:  port,
		dialIP:     append(net.IP(nil), dstIP...),
		dialPort:   dstPort,
		proto:      proto,
		translated: translated,
	}, true
}

func (g *Gateway) sweepLocked() {
	if g.flows == nil {
		return
	}
	for id, plan := range g.flows.m {
		if plan == nil || g.flowAllowed(*plan) {
			continue
		}
		if plan.host != nil {
			_ = plan.host.Close()
		}
		if plan.cancel != nil {
			plan.cancel()
		}
		delete(g.flows.m, id)
	}
}

// attachHost records the host socket for a tracked flow. A snapshot that
// already disallowed the flow returns false and the caller closes host.
func (g *Gateway) attachHost(id uint64, host net.Conn) bool {
	g.adm.Lock()
	defer g.adm.Unlock()
	if g.flows == nil {
		return false
	}
	plan := g.flows.m[id]
	if plan == nil || plan.ctx == nil || plan.ctx.Err() != nil {
		return false
	}
	plan.host = host
	return true
}

func (g *Gateway) flowAllowed(p dialPlan) bool {
	if g.policy == nil || !g.policy.Allow(p.guestIP, p.guestPort, p.proto) {
		return false
	}
	if g.policy.HardDenied(p.dialIP) {
		return false
	}
	if !p.translated {
		return true
	}
	snap, ok := g.policy.snapshot()
	if !ok {
		return false
	}
	return netpolicy.AllowedForward(snap, p.guestIP.String(), int32(p.guestPort), protoName(p.proto), p.dialIP.String(), int32(p.dialPort))
}

func matchVIP(snap netpolicy.Snapshot, ip net.IP, port int, proto Proto) bool {
	key := net.JoinHostPort(ip.String(), strconv.Itoa(port)) + "/" + protoName(proto)
	for i := range snap.ServiceVIPs {
		if snap.ServiceVIPs[i].Key == key {
			return true
		}
	}
	return false
}

// chooseBackend returns the first listed backend that is not a hard deny.
// A VIP with no usable backend is not dialed as itself.
func chooseBackend(p *Policy, snap netpolicy.Snapshot, ip net.IP, port int, proto Proto) (net.IP, int, bool) {
	name := protoName(proto)
	var vip *netpolicy.ServiceVIP
	key := net.JoinHostPort(ip.String(), strconv.Itoa(port)) + "/" + name
	for i := range snap.ServiceVIPs {
		if snap.ServiceVIPs[i].Key == key {
			vip = &snap.ServiceVIPs[i]
			break
		}
	}
	if vip == nil {
		return nil, 0, false
	}
	for _, backend := range vip.Backends {
		bIP, bPort, ok := parseBackend(backend.Address)
		if !ok {
			continue
		}
		if p != nil && p.HardDenied(bIP) {
			continue
		}
		if !netpolicy.AllowedForward(snap, ip.String(), int32(port), name, bIP.String(), int32(bPort)) {
			continue
		}
		return bIP, bPort, true
	}
	return nil, 0, false
}

func parseBackend(addr string) (net.IP, int, bool) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, 0, false
	}
	ip := canon(net.ParseIP(host))
	port, err := strconv.Atoi(portStr)
	if ip == nil || err != nil || port < 1 || port > 65535 {
		return nil, 0, false
	}
	return ip, port, true
}

func protoName(p Proto) string {
	if p == ProtoUDP {
		return "UDP"
	}
	return "TCP"
}
