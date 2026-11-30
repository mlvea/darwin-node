package netgw

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

func (g *Gateway) installForwarders() {
	// maxInFlight is above the conntrack cap so a connection the cap
	// refuses still reaches the handler, which replies with RST. The
	// forwarder's own ceiling drops silently.
	tcpFwd := tcp.NewForwarder(g.stk, 0, g.limits.MaxEntries*4, g.onTCP)
	g.stk.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)
	udpFwd := udp.NewForwarder(g.stk, g.onUDP)
	g.stk.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)
}

func (g *Gateway) onTCP(r *tcp.ForwarderRequest) {
	if !g.trackSession() {
		r.Complete(true)
		return
	}
	defer g.sess.Done()

	id := r.ID()
	dns := g.isDNS(id)
	if !dns && !g.permit(id, ProtoTCP) {
		r.Complete(true)
		return
	}
	if !g.track.tryAcquire() {
		r.Complete(true)
		return
	}
	defer g.track.release()

	seq, ok := g.syns.take(flowKey(id))
	done := make(chan struct{})
	if ok {
		go g.watchSYN(done, id, seq+1)
	}
	wq := new(waiter.Queue)
	ep, err := r.CreateEndpoint(wq)
	close(done)
	if err != nil {
		r.Complete(false)
		return
	}
	defer r.Complete(false)
	conn := gonet.NewTCPConn(wq, ep)
	if dns {
		serveDNSStream(conn, g.dns, g.limits.UDPIdle)
		return
	}
	g.forwardTCP(conn, id)
}

func (g *Gateway) watchSYN(done <-chan struct{}, id stack.TransportEndpointID, seq uint32) {
	timer := time.NewTimer(g.limits.TCPSynTimeout)
	defer timer.Stop()
	select {
	case <-g.ctx.Done():
	case <-done:
	case <-timer.C:
		select {
		case <-done:
		default:
			g.injectRST(id, seq)
		}
	}
}

func (g *Gateway) onUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	wq := new(waiter.Queue)
	ep, tcpErr := r.CreateEndpoint(wq)
	if tcpErr != nil {
		return true
	}
	conn := gonet.NewUDPConn(wq, ep)
	dns := g.isDNS(id)
	if !dns && !g.permit(id, ProtoUDP) {
		_ = conn.Close()
		return true
	}
	if !g.track.tryAcquire() {
		_ = conn.Close()
		return true
	}
	if !g.trackSession() {
		g.track.release()
		_ = conn.Close()
		return true
	}
	go func() {
		defer g.sess.Done()
		defer g.track.release()
		if dns {
			serveDNSPacket(conn, g.dns, g.limits.UDPIdle)
			return
		}
		g.forwardUDP(conn, id)
	}()
	return true
}

func (g *Gateway) permit(id stack.TransportEndpointID, proto Proto) bool {
	ip := addrIP(id.LocalAddress)
	if g.policy == nil {
		return false
	}
	return g.policy.Allow(ip, int(id.LocalPort), proto)
}

func (g *Gateway) isDNS(id stack.TransportEndpointID) bool {
	if id.LocalPort != dnsPort {
		return false
	}
	ip := addrIP(id.LocalAddress)
	return ip4Equal(ip, g.cfg.GatewayIP)
}

func (g *Gateway) forwardTCP(guest net.Conn, id stack.TransportEndpointID) {
	defer func() { _ = guest.Close() }()
	plan, ok := g.admit(id, ProtoTCP)
	if !ok {
		return
	}
	defer plan.release()
	dialCtx, dialCancel := context.WithTimeout(plan.ctx, 30*time.Second)
	host, err := g.dialer.DialContext(dialCtx, plan.network, plan.addr)
	dialCancel()
	if err != nil || plan.ctx.Err() != nil {
		if host != nil {
			_ = host.Close()
		}
		return
	}
	if !g.attachHost(plan.id, host) {
		_ = host.Close()
		return
	}
	defer func() { _ = host.Close() }()
	g.spliceTCP(guest, host, plan.ctx)
}

func (g *Gateway) spliceTCP(guest, host net.Conn, ctx context.Context) {
	defer func() { _ = guest.Close() }()
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = host.Close()
			_ = guest.Close()
		case <-g.ctx.Done():
			_ = host.Close()
			_ = guest.Close()
		case <-stop:
		}
	}()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(host, guest)
		closeWrite(host)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(guest, host)
		closeWrite(guest)
	}()
	wg.Wait()
	close(stop)
}

func (g *Gateway) forwardUDP(guest net.Conn, id stack.TransportEndpointID) {
	defer func() { _ = guest.Close() }()
	buf := make([]byte, 2048)
	_ = guest.SetReadDeadline(time.Now().Add(g.limits.UDPIdle))
	n, err := guest.Read(buf)
	if err != nil || n == 0 {
		return
	}
	plan, ok := g.admit(id, ProtoUDP)
	if !ok {
		return
	}
	defer plan.release()
	ctx, cancel := context.WithTimeout(plan.ctx, g.limits.UDPIdle)
	host, err := g.dialer.DialContext(ctx, plan.network, plan.addr)
	cancel()
	if err != nil || plan.ctx.Err() != nil {
		if host != nil {
			_ = host.Close()
		}
		return
	}
	if !g.attachHost(plan.id, host) {
		_ = host.Close()
		return
	}
	defer func() { _ = host.Close() }()
	go func() {
		select {
		case <-plan.ctx.Done():
			_ = host.Close()
			_ = guest.Close()
		case <-g.ctx.Done():
			_ = host.Close()
			_ = guest.Close()
		}
	}()
	if _, err := host.Write(buf[:n]); err != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		relay(host, guest, g.limits.UDPIdle)
	}()
	go func() {
		defer wg.Done()
		relay(guest, host, g.limits.UDPIdle)
	}()
	wg.Wait()
}

func relay(dst, src net.Conn, idle time.Duration) {
	buf := make([]byte, 2048)
	for {
		if idle > 0 {
			_ = src.SetReadDeadline(time.Now().Add(idle))
		}
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				_ = dst.Close()
				return
			}
		}
		if err != nil {
			_ = dst.Close()
			return
		}
	}
}

func closeWrite(c net.Conn) {
	type writeCloser interface{ CloseWrite() error }
	if wc, ok := c.(writeCloser); ok {
		_ = wc.CloseWrite()
		return
	}
	_ = c.Close()
}

type flow struct {
	src   string
	sport uint16
	dst   string
	dport uint16
}

func flowKey(id stack.TransportEndpointID) flow {
	return flow{
		src:   addrIP(id.RemoteAddress).String(),
		sport: id.RemotePort,
		dst:   addrIP(id.LocalAddress).String(),
		dport: id.LocalPort,
	}
}

type synTable struct {
	mu sync.Mutex
	m  map[flow]uint32
}

func (t *synTable) note(f flow, seq uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[flow]uint32{}
	}
	t.m[f] = seq
}

func (t *synTable) take(f flow) (uint32, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	seq, ok := t.m[f]
	delete(t.m, f)
	return seq, ok
}

type conntrack struct {
	mu  sync.Mutex
	max int
	n   int
}

func (c *conntrack) tryAcquire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n >= c.max {
		return false
	}
	c.n++
	return true
}

func (c *conntrack) release() {
	c.mu.Lock()
	if c.n > 0 {
		c.n--
	}
	c.mu.Unlock()
}
