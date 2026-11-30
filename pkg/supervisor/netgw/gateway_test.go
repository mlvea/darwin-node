package netgw

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func testMAC(last byte) net.HardwareAddr {
	return net.HardwareAddr{0x02, 0x11, 0x22, 0x33, 0x44, last}
}

type scriptResolver struct {
	ips []net.IP
	err error
}

func (s scriptResolver) Lookup(context.Context, string) ([]net.IP, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.ips, nil
}

type recordDialer struct {
	mu    sync.Mutex
	calls []string
	block chan struct{}
	ready chan struct{}
}

func (d *recordDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, network+" "+address)
	d.mu.Unlock()
	if d.ready != nil {
		select {
		case d.ready <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if d.block != nil {
		select {
		case <-d.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	a, b := net.Pipe()
	go func() {
		_, _ = io.Copy(io.Discard, a)
		_ = a.Close()
	}()
	return b, nil
}

func (d *recordDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

type pipeDialer struct {
	mu    sync.Mutex
	conns []net.Conn
	addrs []string
}

func (d *pipeDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	a, b := net.Pipe()
	d.mu.Lock()
	d.conns = append(d.conns, a)
	d.addrs = append(d.addrs, address)
	d.mu.Unlock()
	return b, nil
}

func (d *pipeDialer) wait(t *testing.T) net.Conn {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		if len(d.conns) > 0 {
			c := d.conns[0]
			d.mu.Unlock()
			return c
		}
		d.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("dialer was not called")
	return nil
}

func boot(t *testing.T, mac net.HardwareAddr, cfg Config) (*Gateway, *Guest) {
	t.Helper()
	host, guestFile, err := Socketpair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = host.Close()
		_ = guestFile.Close()
	})
	cfg.GuestMAC = mac
	if cfg.Policy == nil {
		cfg.Policy = NewPolicy()
	}
	if cfg.Resolver == nil {
		cfg.Resolver = scriptResolver{err: ErrNotFound}
	}
	gw, err := Start(host, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close() })
	g, err := NewGuest(guestFile, mac)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Close() })
	return gw, g
}

func TestSocketpairBuffersRaised(t *testing.T) {
	raw, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = unix.Close(raw[0])
		_ = unix.Close(raw[1])
	}()
	base, err := unix.GetsockoptInt(raw[0], unix.SOL_SOCKET, unix.SO_RCVBUF)
	if err != nil {
		t.Fatal(err)
	}
	host, guest, err := Socketpair()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = host.Close()
		_ = guest.Close()
	}()
	var got int
	sc, err := host.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.Control(func(fd uintptr) {
		got, err = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF)
	}); err != nil {
		t.Fatal(err)
	}
	if got <= base {
		t.Fatalf("SO_RCVBUF %d, unconfigured %d", got, base)
	}
	c, err := fileConn(guest)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	_ = host.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 8)
	n, err := host.Read(buf)
	if err != nil || string(buf[:n]) != "hi" {
		t.Fatalf("roundtrip %q %v", buf[:n], err)
	}
}

func TestGatewayDHCPAndARP(t *testing.T) {
	_, g := boot(t, testMAC(1), Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ip, err := g.DHCP(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !ip4Equal(ip, GuestIP) {
		t.Fatalf("lease %s", ip)
	}
	mac, err := g.ARP(ctx, GatewayIP)
	if err != nil {
		t.Fatal(err)
	}
	if !macEqual(mac, GatewayMAC) {
		t.Fatalf("arp %s", mac)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	if _, err := g.ReadFrame(ctx2); !errors.Is(err, os.ErrDeadlineExceeded) && err == nil {
		t.Fatalf("unsolicited frame: %v", err)
	}
}

func TestGatewayARPSpoofDropped(t *testing.T) {
	_, g := boot(t, testMAC(2), Config{})
	spoof := arpRequest(testMAC(9), GuestIP, GatewayIP)
	if err := g.WriteFrame(spoof); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := g.ReadFrame(ctx); err == nil {
		t.Fatal("spoofed arp was answered")
	}
}

func TestGatewayBlocksHostIMDSAndLoopback(t *testing.T) {
	d := &recordDialer{}
	_, g := boot(t, testMAC(3), Config{
		Dialer: d,
		Policy: func() *Policy {
			p := NewPolicy()
			p.SetHostIPs([]net.IP{net.ParseIP("203.0.113.10")})
			return p
		}(),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	blocked := []struct {
		ip   string
		port int
	}{
		{"127.0.0.1", 10250},
		{"169.254.169.254", 80},
		{"203.0.113.10", 22},
		{"10.0.0.1", 80},
		{"100.64.0.1", 80},
	}
	for _, b := range blocked {
		dialCtx, cancelDial := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_, err := g.DialTCP(dialCtx, net.ParseIP(b.ip), b.port)
		cancelDial()
		if err == nil {
			t.Fatalf("dial %s:%d succeeded", b.ip, b.port)
		}
	}
	if d.count() != 0 {
		t.Fatalf("blocked dest opened %d sockets", d.count())
	}
}

func TestGatewayAllowCIDRAndPublicTCP(t *testing.T) {
	d := &pipeDialer{}
	p := NewPolicy()
	if err := p.SetAllow([]string{"10.1.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	_, g := boot(t, testMAC(4), Config{Dialer: d, Policy: p})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	go func() {
		c := d.wait(t)
		buf := make([]byte, 16)
		n, _ := c.Read(buf)
		_, _ = c.Write(buf[:n])
		_ = c.Close()
	}()
	conn, err := g.DialTCP(ctx, net.ParseIP("192.0.2.1"), 80)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("echo %q", buf[:n])
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("10.1.2.3"), 80); err != nil {
		t.Fatal(err)
	}
	denyCtx, cancelDeny := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancelDeny()
	if _, err := g.DialTCP(denyCtx, net.ParseIP("10.2.2.3"), 80); err == nil {
		t.Fatal("10.2.2.3 was not default-denied")
	}
}

func TestGatewayDNSRebindingAndCluster(t *testing.T) {
	gw, g := boot(t, testMAC(5), Config{
		Resolver: scriptResolver{ips: []net.IP{net.ParseIP("192.0.2.9"), net.ParseIP("127.0.0.1")}},
	})
	gw.Cluster().Set("foo.svc.cluster.local", net.ParseIP("10.96.0.10"))
	gw.Cluster().Set("bad.svc.cluster.local", net.ParseIP("127.0.0.1"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	ips, err := g.QueryA(ctx, "foo.svc.cluster.local")
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 1 || !ip4Equal(ips[0], net.ParseIP("10.96.0.10")) {
		t.Fatalf("cluster %v", ips)
	}
	rcode, ips, err := g.Resolve(ctx, "missing.svc.cluster.local", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 3 || len(ips) != 0 {
		t.Fatalf("nxdomain rcode=%d ips=%v", rcode, ips)
	}
	rcode, _, err = g.Resolve(ctx, "bad.svc.cluster.local", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 5 {
		t.Fatalf("cluster loopback rcode %d", rcode)
	}
	rcode, ips, err = g.Resolve(ctx, "example.com", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 0 || len(ips) != 1 || !ip4Equal(ips[0], net.ParseIP("192.0.2.9")) {
		t.Fatalf("upstream rcode=%d ips=%v", rcode, ips)
	}
	gw.Cluster().Set("foo.svc.cluster.local", nil)
	onlyLoop := scriptResolver{ips: []net.IP{net.ParseIP("169.254.169.254")}}
	// Swap is not supported; a second gateway covers the all-blocked case.
	_, g2 := boot(t, testMAC(6), Config{Resolver: onlyLoop})
	if _, err := g2.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	rcode, ips, err = g2.Resolve(ctx, "metadata.internal", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 5 || len(ips) != 0 {
		t.Fatalf("imds rebinding rcode=%d ips=%v", rcode, ips)
	}
}

func TestGatewayCrossSlotIsolation(t *testing.T) {
	d0 := &recordDialer{}
	_, a := boot(t, testMAC(7), Config{Dialer: d0})
	_, b := boot(t, testMAC(8), Config{Dialer: &recordDialer{}})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := a.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	// A frame on slot 0 must not appear on slot 1.
	udp := udpPacket(GuestIP, net.ParseIP("192.0.2.1"), 41000, 9, []byte("slot0"))
	frame := ethernet(GatewayMAC, testMAC(7), etherTypeIPv4, ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp))
	if err := a.WriteFrame(frame); err != nil {
		t.Fatal(err)
	}
	short, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	if _, err := b.ReadFrame(short); err == nil {
		t.Fatal("slot 1 received a slot 0 frame")
	}
}

func TestGatewayConntrackCap(t *testing.T) {
	d := &recordDialer{block: make(chan struct{}), ready: make(chan struct{}, 4)}
	_, g := boot(t, testMAC(9), Config{
		Dialer: d,
		Limits: Limits{MaxEntries: 2, TCPSynTimeout: time.Second, UDPIdle: time.Second},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			c, err := g.DialTCP(ctx, net.ParseIP("192.0.2.1"), 80)
			if c != nil {
				_ = c.Close()
			}
			errc <- err
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-d.ready:
		case <-time.After(3 * time.Second):
			t.Fatal("handshake did not reach dial")
		}
	}
	deny, cancelDeny := context.WithTimeout(context.Background(), time.Second)
	defer cancelDeny()
	if _, err := g.DialTCP(deny, net.ParseIP("192.0.2.1"), 81); err == nil {
		t.Fatal("third connection exceeded the conntrack cap")
	}
	if d.count() != 2 {
		t.Fatalf("dials %d", d.count())
	}
	close(d.block)
	for i := 0; i < 2; i++ {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
}

func TestGatewayFragmentDoesNotDial(t *testing.T) {
	d := &recordDialer{}
	_, g := boot(t, testMAC(10), Config{Dialer: d})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	udp := udpPacket(GuestIP, net.ParseIP("192.0.2.1"), 42000, 80, []byte("frag"))
	ip := ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp)
	ip[6] = 0x20
	if err := g.WriteFrame(ethernet(GatewayMAC, testMAC(10), etherTypeIPv4, ip)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if d.count() != 0 {
		t.Fatalf("fragment dialed %d", d.count())
	}
}
