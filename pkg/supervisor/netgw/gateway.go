package netgw

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// Limits is the per-slot cap. Zero values become the defaults: 4096
// conntrack entries, 60s of UDP idle, and 30s to finish a TCP handshake.
type Limits struct {
	MaxEntries    int
	UDPIdle       time.Duration
	TCPSynTimeout time.Duration
}

func (l Limits) normalized() Limits {
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultMaxEntries
	}
	if l.UDPIdle <= 0 {
		l.UDPIdle = 60 * time.Second
	}
	if l.TCPSynTimeout <= 0 {
		l.TCPSynTimeout = 30 * time.Second
	}
	return l
}

// Config is one slot's gateway. A nil Policy is filled with HostIPs and
// the built-in denies. A nil Resolver is the host resolver. A nil Dialer
// is net.Dialer. Cluster may be nil; Cluster returns the table the
// gateway actually uses so a later snapshot can fill it.
type Config struct {
	GuestMAC   net.HardwareAddr
	GuestIP    net.IP
	GatewayIP  net.IP
	GatewayMAC net.HardwareAddr
	PrefixLen  int
	MTU        uint32
	Policy     *Policy
	Cluster    *ClusterTable
	Resolver   Resolver
	Dialer     Dialer
	Limits     Limits
	AllowIPv6  bool
	AllowVLAN  bool
}

// Dialer opens the host socket for one permitted flow. Tests substitute
// it so the suite never touches the network.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Gateway terminates the host end of one slot's socketpair.
type Gateway struct {
	cfg      Config
	conn     net.Conn
	policy   *Policy
	cluster  *ClusterTable
	resolver Resolver
	dialer   Dialer
	limits   Limits
	dns      dnsServer
	filter   Filter

	stk *stack.Stack
	ep  *linkEP

	track *conntrack
	syns  synTable

	// adm covers snapshot install, cluster replace, and the flow table.
	// Hold it across a policy read and a cluster read when the answer
	// must come from one snapshot. Do not hold it across a host dial.
	adm   sync.Mutex
	flows *flowTable

	ctx    context.Context
	cancel context.CancelFunc

	readWG sync.WaitGroup
	sess   sync.WaitGroup
	sessMu sync.Mutex
	closed bool

	drops atomic.Uint64
	once  sync.Once
}

// Start owns a dup of host and serves DHCP, ARP, DNS, and NAT until Close.
// host itself is left open.
func Start(host *os.File, cfg Config) (*Gateway, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	c, err := fileConn(host)
	if err != nil {
		return nil, err
	}
	g := &Gateway{
		cfg:      cfg,
		conn:     c,
		policy:   cfg.Policy,
		cluster:  cfg.Cluster,
		resolver: cfg.Resolver,
		dialer:   cfg.Dialer,
		limits:   cfg.Limits,
		filter: Filter{
			GuestMAC:   cfg.GuestMAC,
			GatewayMAC: cfg.GatewayMAC,
			GuestIP:    cfg.GuestIP,
			AllowIPv6:  cfg.AllowIPv6,
			AllowVLAN:  cfg.AllowVLAN,
		},
		track: &conntrack{max: cfg.Limits.MaxEntries},
	}
	g.dns = dnsServer{policy: g.policy, cluster: g.cluster, resolver: g.resolver, adm: &g.adm}
	g.ctx, g.cancel = context.WithCancel(context.Background())
	g.ep = newLinkEP(cfg.MTU, cfg.GatewayMAC, cfg.GuestMAC, func(b []byte) error {
		if g.ctx.Err() != nil {
			return net.ErrClosed
		}
		_, err := g.conn.Write(b)
		return err
	})
	stk, err := newStack(g.ep, cfg.GatewayIP, cfg.PrefixLen)
	if err != nil {
		_ = c.Close()
		g.cancel()
		return nil, fmt.Errorf("netgw stack: %w", err)
	}
	g.stk = stk
	g.installForwarders()
	g.readWG.Add(1)
	go g.readLoop()
	return g, nil
}

func normalizeConfig(cfg Config) (Config, error) {
	if len(cfg.GuestMAC) != 6 {
		return cfg, fmt.Errorf("netgw: guest mac")
	}
	cfg.GuestMAC = append(net.HardwareAddr(nil), cfg.GuestMAC...)
	if cfg.GuestIP == nil {
		cfg.GuestIP = GuestIP
	}
	if cfg.GatewayIP == nil {
		cfg.GatewayIP = GatewayIP
	}
	if cfg.GatewayMAC == nil {
		cfg.GatewayMAC = GatewayMAC
	}
	cfg.GuestIP = append(net.IP(nil), cfg.GuestIP.To4()...)
	cfg.GatewayIP = append(net.IP(nil), cfg.GatewayIP.To4()...)
	cfg.GatewayMAC = append(net.HardwareAddr(nil), cfg.GatewayMAC...)
	if cfg.GuestIP == nil || cfg.GatewayIP == nil {
		return cfg, fmt.Errorf("netgw: address")
	}
	if cfg.PrefixLen == 0 {
		cfg.PrefixLen = PrefixLen
	}
	if cfg.MTU == 0 {
		cfg.MTU = MTU
	}
	cfg.Limits = cfg.Limits.normalized()
	if cfg.Policy == nil {
		p := NewPolicy()
		p.SetGateway(cfg.GatewayIP)
		ips, err := HostIPs()
		if err != nil {
			return cfg, fmt.Errorf("netgw host addresses: %w", err)
		}
		p.SetHostIPs(ips)
		cfg.Policy = p
	} else {
		cfg.Policy.SetGateway(cfg.GatewayIP)
	}
	if cfg.Cluster == nil {
		cfg.Cluster = &ClusterTable{}
	}
	if cfg.Resolver == nil {
		cfg.Resolver = SystemResolver{}
	}
	if cfg.Dialer == nil {
		cfg.Dialer = &net.Dialer{}
	}
	return cfg, nil
}

// Policy is the dial gate. A later snapshot replaces its allow list.
func (g *Gateway) Policy() *Policy {
	if g == nil {
		return nil
	}
	return g.policy
}

// Cluster is the *.svc.cluster.local table.
func (g *Gateway) Cluster() *ClusterTable {
	if g == nil {
		return nil
	}
	return g.cluster
}

// Drops is how many frames the filter discarded.
func (g *Gateway) Drops() uint64 {
	if g == nil {
		return 0
	}
	return g.drops.Load()
}

// Close stops the read loop, aborts in-flight handshakes, and waits for
// sessions. It does not close the file passed to Start.
func (g *Gateway) Close() error {
	if g == nil {
		return nil
	}
	g.once.Do(func() {
		g.sessMu.Lock()
		g.closed = true
		g.sessMu.Unlock()
		g.cancel()
		_ = g.conn.Close()
		g.readWG.Wait()
		if g.stk != nil {
			g.stk.Destroy()
		}
		g.sess.Wait()
	})
	return nil
}

func (g *Gateway) trackSession() bool {
	g.sessMu.Lock()
	defer g.sessMu.Unlock()
	if g.closed {
		return false
	}
	g.sess.Add(1)
	return true
}

func (g *Gateway) readLoop() {
	defer g.readWG.Done()
	buf := make([]byte, 65536)
	for {
		n, err := g.conn.Read(buf)
		if err != nil {
			return
		}
		g.handleFrame(buf[:n])
	}
}

func (g *Gateway) handleFrame(b []byte) {
	fr, err := ParseFrame(b)
	if err != nil {
		g.drops.Add(1)
		return
	}
	switch action, _ := g.filter.Decide(fr); action {
	case ActionARP:
		g.replyARP(fr)
	case ActionDHCP:
		if fr.IPv4 == nil || fr.IPv4.UDP == nil {
			g.drops.Add(1)
			return
		}
		reply := dhcpReply(fr.IPv4.UDP.Payload, g.cfg.GuestMAC, g.cfg.GuestIP, g.cfg.GatewayIP, g.cfg.GatewayMAC, uint16(g.cfg.MTU))
		if reply == nil {
			g.drops.Add(1)
			return
		}
		_ = g.ep.writeDatagram(reply)
	case ActionIPv4:
		g.injectIPv4(b, fr)
	default:
		// ActionUnsupported (IPv6 or VLAN with the flag on) is dropped
		// here as well. v1 does not forward those frames.
		g.drops.Add(1)
	}
}

func (g *Gateway) replyARP(fr Frame) {
	if fr.ARP == nil || !ip4Equal(fr.ARP.TgtIP, g.cfg.GatewayIP) {
		g.drops.Add(1)
		return
	}
	reply := arpReplyFrame(g.cfg.GuestMAC, g.cfg.GatewayMAC, g.cfg.GatewayIP, fr.ARP.SenderIP)
	_ = g.ep.writeDatagram(reply)
}

func (g *Gateway) injectIPv4(frame []byte, fr Frame) {
	ip := fr.IPv4
	if ip == nil || (ip.Protocol != protoTCP && ip.Protocol != protoUDP) {
		g.drops.Add(1)
		return
	}
	if !g.deliverable(ip) {
		if ip.TCP != nil {
			g.rejectTCP(ip)
		}
		g.drops.Add(1)
		return
	}
	if len(frame) < 14+20 {
		g.drops.Add(1)
		return
	}
	total := int(binary.BigEndian.Uint16(frame[16:18]))
	if total < 20 || 14+total > len(frame) {
		g.drops.Add(1)
		return
	}
	raw := append([]byte(nil), frame[14:14+total]...)
	if ip.TCP != nil && ip.TCP.Flags&tcpSYN != 0 && ip.TCP.Flags&tcpACK == 0 {
		g.syns.note(flow{
			src:   ip.Src.String(),
			sport: ip.TCP.Src,
			dst:   ip.Dst.String(),
			dport: ip.TCP.Dst,
		}, ip.TCP.Seq)
	}
	g.ep.inject(header.IPv4ProtocolNumber, raw)
}

func (g *Gateway) deliverable(ip *IPv4) bool {
	var port int
	var proto Proto
	switch {
	case ip.TCP != nil:
		port = int(ip.TCP.Dst)
		proto = ProtoTCP
	case ip.UDP != nil:
		port = int(ip.UDP.Dst)
		proto = ProtoUDP
	default:
		return false
	}
	if port == dnsPort && ip4Equal(ip.Dst, g.cfg.GatewayIP) {
		return true
	}
	if port == dhcpServerPort && proto == ProtoUDP && ip4Equal(ip.Dst, g.cfg.GatewayIP) {
		return true
	}
	if g.policy == nil {
		return false
	}
	return g.policy.Allow(ip.Dst, port, proto)
}

func (g *Gateway) rejectTCP(ip *IPv4) {
	th := ip.TCP
	if th == nil || g.ep == nil {
		return
	}
	seg := tcpSegment(ip.Dst, ip.Src, th.Dst, th.Src, 0, th.Seq+1, tcpRST|tcpACK, nil, nil)
	pkt := ipv4Packet(ip.Dst, ip.Src, protoTCP, 1, seg)
	_ = g.ep.writeDatagram(ethernet(g.cfg.GuestMAC, g.cfg.GatewayMAC, etherTypeIPv4, pkt))
}

func (g *Gateway) injectRST(id stack.TransportEndpointID, seq uint32) {
	src := addrIP(id.RemoteAddress)
	dst := addrIP(id.LocalAddress)
	if src == nil || dst == nil || g.ep == nil {
		return
	}
	seg := tcpSegment(src, dst, id.RemotePort, id.LocalPort, seq, 0, tcpRST, nil, nil)
	pkt := ipv4Packet(src, dst, protoTCP, 1, seg)
	g.ep.inject(header.IPv4ProtocolNumber, pkt)
}
