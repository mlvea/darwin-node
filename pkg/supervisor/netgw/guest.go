package netgw

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Guest is the guest end of the socketpair. It speaks Ethernet: DHCP, ARP,
// DNS, and one TCP stream at a time. Tests and the simulator use it in
// place of a macOS guest.
type Guest struct {
	conn net.Conn
	mac  net.HardwareAddr
	gw   net.HardwareAddr
	ip   net.IP
	id   atomic.Uint32
	port atomic.Uint32

	mu sync.Mutex
}

// NewGuest dups f and speaks Ethernet on the dup. Closing the Guest does
// not close f.
func NewGuest(f *os.File, mac net.HardwareAddr) (*Guest, error) {
	if f == nil {
		return nil, fmt.Errorf("netgw: nil guest file")
	}
	if len(mac) != 6 {
		return nil, fmt.Errorf("netgw: guest mac")
	}
	c, err := fileConn(f)
	if err != nil {
		return nil, err
	}
	g := &Guest{
		conn: c,
		mac:  append(net.HardwareAddr(nil), mac...),
		gw:   append(net.HardwareAddr(nil), GatewayMAC...),
	}
	g.port.Store(40000)
	return g, nil
}

// Close closes the guest dup.
func (g *Guest) Close() error {
	if g == nil || g.conn == nil {
		return nil
	}
	return g.conn.Close()
}

// IP is the address learned from DHCP. It is nil before DHCP.
func (g *Guest) IP() net.IP {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ip == nil {
		return nil
	}
	return append(net.IP(nil), g.ip...)
}

// WriteFrame sends one Ethernet frame.
func (g *Guest) WriteFrame(b []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, err := g.conn.Write(b)
	return err
}

// ReadFrame reads one Ethernet frame.
func (g *Guest) ReadFrame(ctx context.Context) (Frame, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.readFrameLocked(ctx)
}

// DHCP runs DISCOVER then REQUEST and stores the leased address.
func (g *Guest) DHCP(ctx context.Context) (net.IP, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	xid := uint32(0x4e657400) ^ uint32(g.mac[5])<<8 ^ uint32(g.mac[4])
	if err := g.writeUnlocked(g.dhcpPacket(dhcpDiscover, xid, nil)); err != nil {
		return nil, err
	}
	offer, err := g.waitDHCP(ctx, xid, dhcpOffer)
	if err != nil {
		return nil, err
	}
	if err := g.writeUnlocked(g.dhcpPacket(dhcpRequest, xid, offer)); err != nil {
		return nil, err
	}
	ack, err := g.waitDHCP(ctx, xid, dhcpAck)
	if err != nil {
		return nil, err
	}
	g.ip = append(net.IP(nil), ack...)
	return append(net.IP(nil), ack...), nil
}

// ARP asks for ip and returns the sender MAC of the reply.
func (g *Guest) ARP(ctx context.Context, ip net.IP) (net.HardwareAddr, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	src := g.ip
	if src == nil {
		src = net.IPv4zero
	}
	if err := g.writeUnlocked(arpRequest(g.mac, src, ip)); err != nil {
		return nil, err
	}
	for {
		fr, err := g.readFrameLocked(ctx)
		if err != nil {
			return nil, err
		}
		if fr.EtherType != etherTypeARP || fr.ARP == nil || fr.ARP.Op != 2 {
			continue
		}
		if ip4Equal(fr.ARP.SenderIP, ip) {
			return append(net.HardwareAddr(nil), fr.ARP.SenderMAC...), nil
		}
	}
}

// QueryA sends a DNS A query to the gateway and returns the answer addresses.
func (g *Guest) QueryA(ctx context.Context, name string) ([]net.IP, error) {
	_, ips, err := g.Resolve(ctx, name, 1)
	return ips, err
}

// QueryAAAA sends a DNS AAAA query to the gateway.
func (g *Guest) QueryAAAA(ctx context.Context, name string) ([]net.IP, error) {
	_, ips, err := g.Resolve(ctx, name, 28)
	return ips, err
}

// Resolve sends one DNS query and returns the RCODE plus any addresses
// the gateway was willing to publish.
func (g *Guest) Resolve(ctx context.Context, name string, qtype uint16) (int, []net.IP, error) {
	return g.query(ctx, name, qtype)
}

func (g *Guest) query(ctx context.Context, name string, qtype uint16) (int, []net.IP, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ip == nil {
		return 0, nil, fmt.Errorf("netgw: guest has no address")
	}
	const id = 0x0d15
	payload := dnsQuery(id, name, qtype)
	udp := udpPacket(g.ip, GatewayIP, 53000, dnsPort, payload)
	ip := ipv4Packet(g.ip, GatewayIP, protoUDP, g.nextID(), udp)
	if err := g.writeUnlocked(ethernet(g.gw, g.mac, etherTypeIPv4, ip)); err != nil {
		return 0, nil, err
	}
	for {
		fr, err := g.readFrameLocked(ctx)
		if err != nil {
			return 0, nil, err
		}
		if fr.IPv4 == nil || fr.IPv4.UDP == nil || fr.IPv4.UDP.Src != dnsPort {
			continue
		}
		msg := fr.IPv4.UDP.Payload
		if len(msg) < 12 || binary.BigEndian.Uint16(msg[0:2]) != id {
			continue
		}
		return int(msg[3] & 0x0f), dnsAnswers(msg), nil
	}
}

// DialTCP completes a TCP handshake with dst:port through the gateway.
func (g *Guest) DialTCP(ctx context.Context, dst net.IP, port int) (net.Conn, error) {
	g.mu.Lock()
	if g.ip == nil {
		g.mu.Unlock()
		return nil, fmt.Errorf("netgw: guest has no address")
	}
	sport := uint16(g.port.Add(1))
	const iss = 1000
	g.writeTCP(dst, sport, uint16(port), iss, 0, tcpSYN, nil)
	for {
		fr, err := g.readFrameLocked(ctx)
		if err != nil {
			g.mu.Unlock()
			return nil, err
		}
		th, ok := matchTCP(fr, g.ip, dst, sport, uint16(port))
		if !ok {
			continue
		}
		if th.Flags&tcpRST != 0 {
			g.mu.Unlock()
			return nil, fmt.Errorf("netgw: reset")
		}
		if th.Flags&tcpSYN == 0 || th.Flags&tcpACK == 0 || th.Ack != iss+1 {
			continue
		}
		c := &tcpConn{
			g:     g,
			dst:   append(net.IP(nil), dst.To4()...),
			sport: sport,
			dport: uint16(port),
			snd:   iss + 1,
			ackd:  iss + 1,
			rcv:   th.Seq + 1,
			ctx:   ctx,
		}
		g.writeTCP(dst, sport, uint16(port), c.snd, c.rcv, tcpACK, nil)
		g.mu.Unlock()
		return c, nil
	}
}

func (g *Guest) dhcpPacket(kind byte, xid uint32, offer net.IP) []byte {
	b := make([]byte, 240, 260)
	b[0] = dhcpOpRequest
	b[1] = 1
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:], xid)
	binary.BigEndian.PutUint16(b[10:], 0x8000)
	copy(b[28:34], g.mac)
	binary.BigEndian.PutUint32(b[236:], dhcpMagic)
	b = append(b, optMsgType, 1, kind)
	if kind == dhcpRequest && offer != nil {
		b = append(b, optRequested, 4)
		b = appendIP(b, offer)
		b = append(b, optServerID, 4)
		b = appendIP(b, GatewayIP)
	}
	b = append(b, optEnd)
	udp := udpPacket(net.IPv4zero, net.IPv4bcast, dhcpClientPort, dhcpServerPort, b)
	ip := ipv4Packet(net.IPv4zero, net.IPv4bcast, protoUDP, g.nextID(), udp)
	return ethernet(broadcastMAC, g.mac, etherTypeIPv4, ip)
}

func (g *Guest) waitDHCP(ctx context.Context, xid uint32, want byte) (net.IP, error) {
	for {
		fr, err := g.readFrameLocked(ctx)
		if err != nil {
			return nil, err
		}
		if fr.IPv4 == nil || fr.IPv4.UDP == nil || fr.IPv4.UDP.Src != dhcpServerPort {
			continue
		}
		body := fr.IPv4.UDP.Payload
		if len(body) < 240 || binary.BigEndian.Uint32(body[4:8]) != xid {
			continue
		}
		msg, ok := parseDHCPReply(body)
		if !ok || msg.kind != want {
			continue
		}
		return msg.yiaddr, nil
	}
}

func (g *Guest) writeTCP(dst net.IP, sport, dport uint16, seq, ack uint32, flags uint8, payload []byte) {
	var opts []byte
	if flags&tcpSYN != 0 && flags&tcpACK == 0 {
		// MSS 1460. gVisor completes the handshake from this option.
		opts = []byte{2, 4, 0x05, 0xb4}
	}
	seg := tcpSegment(g.ip, dst, sport, dport, seq, ack, flags, opts, payload)
	pkt := ipv4Packet(g.ip, dst, protoTCP, g.nextID(), seg)
	_ = g.writeUnlocked(ethernet(g.gw, g.mac, etherTypeIPv4, pkt))
}

func (g *Guest) nextID() uint16 {
	return uint16(g.id.Add(1))
}

func (g *Guest) writeUnlocked(b []byte) error {
	_, err := g.conn.Write(b)
	return err
}

func (g *Guest) readFrameLocked(ctx context.Context) (Frame, error) {
	dl, ok := ctx.Deadline()
	if !ok {
		dl = time.Now().Add(3 * time.Second)
	}
	_ = g.conn.SetReadDeadline(dl)
	buf := make([]byte, 65536)
	n, err := g.conn.Read(buf)
	if err != nil {
		return Frame{}, err
	}
	return ParseFrame(buf[:n])
}

type dhcpReplyMsg struct {
	kind   byte
	yiaddr net.IP
}

func parseDHCPReply(b []byte) (dhcpReplyMsg, bool) {
	if len(b) < 240 || b[0] != dhcpOpReply {
		return dhcpReplyMsg{}, false
	}
	if binary.BigEndian.Uint32(b[236:240]) != dhcpMagic {
		return dhcpReplyMsg{}, false
	}
	msg := dhcpReplyMsg{yiaddr: copyIP(b[16:20])}
	opts := b[240:]
	for len(opts) > 0 {
		code := opts[0]
		if code == optEnd {
			break
		}
		if code == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || int(opts[1]) > len(opts)-2 {
			return dhcpReplyMsg{}, false
		}
		n := int(opts[1])
		val := opts[2 : 2+n]
		if code == optMsgType && n == 1 {
			msg.kind = val[0]
		}
		opts = opts[2+n:]
	}
	return msg, msg.kind != 0
}

func matchTCP(fr Frame, src, dst net.IP, sport, dport uint16) (TCP, bool) {
	if fr.IPv4 == nil || fr.IPv4.TCP == nil {
		return TCP{}, false
	}
	th := *fr.IPv4.TCP
	if th.Src != dport || th.Dst != sport {
		return TCP{}, false
	}
	if !ip4Equal(fr.IPv4.Src, dst) || !ip4Equal(fr.IPv4.Dst, src) {
		return TCP{}, false
	}
	return th, true
}

func dnsAnswers(msg []byte) []net.IP {
	if len(msg) < 12 {
		return nil
	}
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	off := 12
	for i := 0; i < qd; i++ {
		next, err := skipName(msg, off)
		if err != nil || next+4 > len(msg) {
			return nil
		}
		off = next + 4
	}
	var out []net.IP
	for i := 0; i < an; i++ {
		next, err := skipName(msg, off)
		if err != nil || next+10 > len(msg) {
			return out
		}
		typ := binary.BigEndian.Uint16(msg[next:])
		rdl := int(binary.BigEndian.Uint16(msg[next+8:]))
		rd := next + 10
		if rd+rdl > len(msg) {
			return out
		}
		switch typ {
		case 1:
			if rdl == 4 {
				out = append(out, copyIP(msg[rd:rd+4]))
			}
		case 28:
			if rdl == 16 {
				out = append(out, copyIP(msg[rd:rd+16]))
			}
		}
		off = rd + rdl
	}
	return out
}

func skipName(msg []byte, off int) (int, error) {
	if off < 0 || off >= len(msg) {
		return 0, errors.New("name")
	}
	for jumps := 0; jumps < 8; jumps++ {
		if off >= len(msg) {
			return 0, errors.New("name")
		}
		n := int(msg[off])
		switch {
		case n == 0:
			return off + 1, nil
		case n&0xC0 == 0xC0:
			if off+1 >= len(msg) {
				return 0, errors.New("name")
			}
			return off + 2, nil
		case n&0xC0 != 0:
			return 0, errors.New("name")
		default:
			if off+1+n > len(msg) {
				return 0, errors.New("name")
			}
			off += 1 + n
		}
	}
	return 0, errors.New("name")
}

// tcpConn is a guest TCP socket. Read and Write take Guest.mu. One guest
// has one active conn; the gateway tests do not overlap them.
type tcpConn struct {
	g     *Guest
	dst   net.IP
	sport uint16
	dport uint16
	snd   uint32
	ackd  uint32
	rcv   uint32
	early []byte
	ctx   context.Context
	err   error
}

func (c *tcpConn) Read(b []byte) (int, error) {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	for {
		if len(c.early) > 0 {
			n := copy(b, c.early)
			c.early = c.early[n:]
			return n, nil
		}
		th, err := c.next()
		if err != nil {
			return 0, err
		}
		if len(th.Payload) > 0 {
			c.rcv += uint32(len(th.Payload))
			c.g.writeTCP(c.dst, c.sport, c.dport, c.snd, c.rcv, tcpACK, nil)
			n := copy(b, th.Payload)
			if n < len(th.Payload) {
				c.early = append([]byte(nil), th.Payload[n:]...)
			}
			return n, nil
		}
		if th.Flags&tcpFIN != 0 {
			c.rcv++
			c.g.writeTCP(c.dst, c.sport, c.dport, c.snd, c.rcv, tcpACK, nil)
			c.err = io.EOF
			return 0, io.EOF
		}
	}
}

func (c *tcpConn) Write(b []byte) (int, error) {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	c.g.writeTCP(c.dst, c.sport, c.dport, c.snd, c.rcv, tcpPSH|tcpACK, b)
	end := c.snd + uint32(len(b))
	c.snd = end
	for c.ackd < end {
		th, err := c.next()
		if err != nil {
			return 0, err
		}
		if th.Flags&tcpACK != 0 && th.Ack >= c.ackd {
			c.ackd = th.Ack
		}
		if len(th.Payload) > 0 {
			c.rcv += uint32(len(th.Payload))
			c.early = append(c.early, th.Payload...)
			c.g.writeTCP(c.dst, c.sport, c.dport, c.snd, c.rcv, tcpACK, nil)
		}
		if th.Flags&tcpRST != 0 {
			c.err = fmt.Errorf("netgw: reset")
			return 0, c.err
		}
	}
	return len(b), nil
}

func (c *tcpConn) next() (TCP, error) {
	for {
		fr, err := c.g.readFrameLocked(c.ctx)
		if err != nil {
			return TCP{}, err
		}
		th, ok := matchTCP(fr, c.g.ip, c.dst, c.sport, c.dport)
		if !ok {
			continue
		}
		if th.Flags&tcpRST != 0 {
			c.err = fmt.Errorf("netgw: reset")
			return TCP{}, c.err
		}
		return th, nil
	}
}

func (c *tcpConn) Close() error {
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	if c.err == io.EOF {
		return nil
	}
	c.g.writeTCP(c.dst, c.sport, c.dport, c.snd, c.rcv, tcpFIN|tcpACK, nil)
	c.snd++
	c.err = io.EOF
	return nil
}

func (c *tcpConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: c.g.IP(), Port: int(c.sport)}
}
func (c *tcpConn) RemoteAddr() net.Addr             { return &net.TCPAddr{IP: c.dst, Port: int(c.dport)} }
func (c *tcpConn) SetDeadline(time.Time) error      { return nil }
func (c *tcpConn) SetReadDeadline(time.Time) error  { return nil }
func (c *tcpConn) SetWriteDeadline(time.Time) error { return nil }
