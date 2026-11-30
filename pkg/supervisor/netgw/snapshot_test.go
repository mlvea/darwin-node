package netgw

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

func sealed(t *testing.T, snap netpolicy.Snapshot) netpolicy.Snapshot {
	t.Helper()
	if snap.Version == 0 {
		snap.Version = netpolicy.SchemaVersion
	}
	if snap.Generation == 0 {
		snap.Generation = 1
	}
	if snap.Pod.Namespace == "" {
		snap.Pod = netpolicy.PodRef{Namespace: "ns", Name: "pod", UID: "uid-1"}
	}
	if snap.Egress.Mode == "" {
		snap.Egress.Mode = netpolicy.EgressAllowPublic
	}
	if snap.Egress.Rules == nil {
		snap.Egress.Rules = []netpolicy.AllowRule{}
	}
	if snap.DeniedCIDRs == nil {
		snap.DeniedCIDRs = netpolicy.DefaultDeniedCIDRs()
	}
	if snap.ClusterDNS == nil {
		snap.ClusterDNS = netpolicy.DNSRecords{}
	}
	if snap.ServiceVIPs == nil {
		snap.ServiceVIPs = netpolicy.ServiceVIPMap{}
	}
	snap.SumHash()
	return snap
}

func vipSnap(mode string, rules []netpolicy.AllowRule) netpolicy.Snapshot {
	return netpolicy.Snapshot{
		Egress: netpolicy.EgressAllow{Mode: mode, Rules: rules},
		ClusterDNS: netpolicy.DNSRecords{{
			Name:      "web.default.svc.cluster.local",
			ClusterIP: "10.96.0.20",
		}},
		ServiceVIPs: netpolicy.ServiceVIPMap{{
			Key:       "10.96.0.20:80/TCP",
			ClusterIP: "10.96.0.20",
			Port:      80,
			Protocol:  "TCP",
			Backends: []netpolicy.Backend{
				{Address: "127.0.0.1:8080", Kind: netpolicy.BackendPod},
				{Address: "10.244.1.5:8080", Kind: netpolicy.BackendPod},
			},
		}},
	}
}

func TestGatewaySnapshotBeforeApplyIsDefaultDeny(t *testing.T) {
	d := &pipeDialer{}
	gw, g := boot(t, testMAC(11), Config{Dialer: d})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	rcode, ips, err := g.Resolve(ctx, "web.default.svc.cluster.local", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 3 || len(ips) != 0 {
		t.Fatalf("cluster name before a snapshot rcode=%d ips=%v", rcode, ips)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("10.96.0.20"), 80); err == nil {
		t.Fatal("cluster VIP was dialable before a snapshot")
	}
	if d.count() != 0 {
		t.Fatalf("default policy opened %d sockets", d.count())
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("192.0.2.1"), 80); err != nil {
		t.Fatal(err)
	}
	_ = gw
}

func TestGatewaySnapshotEnforcesVIPDNSAndHardDenies(t *testing.T) {
	d := &pipeDialer{}
	p := NewPolicy()
	p.SetHostIPs([]net.IP{net.ParseIP("203.0.113.10")})
	gw, g := boot(t, testMAC(12), Config{Dialer: d, Policy: p})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	snap := sealed(t, vipSnap(netpolicy.EgressAllowPublic, nil))
	if err := gw.ApplySnapshot(snap); err != nil {
		t.Fatal(err)
	}
	ips, err := g.QueryA(ctx, "web.default.svc.cluster.local")
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 1 || !ip4Equal(ips[0], net.ParseIP("10.96.0.20")) {
		t.Fatalf("svc dns %v", ips)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("10.244.1.5"), 8080); err == nil {
		t.Fatal("direct backend pod IP was dialable")
	}
	before := d.count()
	if _, err := g.DialTCP(ctx, net.ParseIP("10.96.0.20"), 80); err != nil {
		t.Fatal(err)
	}
	if got := d.waitAddr(t); got != "10.244.1.5:8080" {
		t.Fatalf("vip dialed %q", got)
	}
	if d.count() != before+1 {
		t.Fatalf("dials %d, want %d", d.count(), before+1)
	}
	for _, b := range []struct {
		ip   string
		port int
	}{
		{"127.0.0.1", 80},
		{"203.0.113.10", 22},
		{"100.64.0.1", 80},
	} {
		dialCtx, cancelDial := context.WithTimeout(context.Background(), 400*time.Millisecond)
		_, err := g.DialTCP(dialCtx, net.ParseIP(b.ip), b.port)
		cancelDial()
		if err == nil {
			t.Fatalf("hard deny %s:%d was allowed by the snapshot", b.ip, b.port)
		}
	}
	gone := sealed(t, netpolicy.Snapshot{
		Generation: 2,
		Egress:     netpolicy.EgressAllow{Mode: netpolicy.EgressAllowPublic},
	})
	if err := gw.ApplySnapshot(gone); err != nil {
		t.Fatal(err)
	}
	rcode, ips, err := g.Resolve(ctx, "web.default.svc.cluster.local", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rcode != 3 || len(ips) != 0 {
		t.Fatalf("stale cluster name rcode=%d ips=%v", rcode, ips)
	}
}

func TestGatewaySnapshotDenyModeAndWideRule(t *testing.T) {
	d := &pipeDialer{}
	gw, g := boot(t, testMAC(13), Config{Dialer: d})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	deny := sealed(t, netpolicy.Snapshot{
		Egress: netpolicy.EgressAllow{Mode: netpolicy.EgressDeny, Rules: []netpolicy.AllowRule{}},
	})
	if err := gw.ApplySnapshot(deny); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("192.0.2.1"), 80); err == nil {
		t.Fatal("deny mode allowed a public dial")
	}
	wide := sealed(t, netpolicy.Snapshot{
		Generation: 2,
		Egress: netpolicy.EgressAllow{Mode: netpolicy.EgressDeny, Rules: []netpolicy.AllowRule{{
			CIDR: "0.0.0.0/0",
		}}},
	})
	if err := gw.ApplySnapshot(wide); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("192.0.2.1"), 443); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("10.1.2.3"), 22); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("127.0.0.1"), 80); err == nil {
		t.Fatal("0.0.0.0/0 lifted the loopback hard deny")
	}
	if d.last() == "127.0.0.1:80" {
		t.Fatal("loopback opened a host socket")
	}
}

func TestGatewaySnapshotTearsDownDisallowedFlow(t *testing.T) {
	d := &pipeDialer{}
	gw, g := boot(t, testMAC(14), Config{Dialer: d})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.DHCP(ctx); err != nil {
		t.Fatal(err)
	}
	open := sealed(t, netpolicy.Snapshot{Egress: netpolicy.EgressAllow{Mode: netpolicy.EgressAllowPublic}})
	if err := gw.ApplySnapshot(open); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DialTCP(ctx, net.ParseIP("192.0.2.8"), 80); err != nil {
		t.Fatal(err)
	}
	c := d.wait(t)
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := c.Read(buf)
		errCh <- err
	}()
	deny := sealed(t, netpolicy.Snapshot{
		Generation: 2,
		Egress:     netpolicy.EgressAllow{Mode: netpolicy.EgressDeny, Rules: []netpolicy.AllowRule{}},
	})
	if err := gw.ApplySnapshot(deny); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("disallowed flow stayed open")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disallowed flow was not torn down")
	}
	dials := d.count()
	dialCtx, cancelDial := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancelDial()
	if _, err := g.DialTCP(dialCtx, net.ParseIP("192.0.2.9"), 80); err == nil {
		t.Fatal("new dial was allowed after deny")
	}
	if d.count() != dials {
		t.Fatalf("denied dial opened a socket (%d -> %d)", dials, d.count())
	}
}

func (d *pipeDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.addrs)
}

func (d *pipeDialer) last() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.addrs) == 0 {
		return ""
	}
	return d.addrs[len(d.addrs)-1]
}

func (d *pipeDialer) waitAddr(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := d.last(); got != "" {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("dialer was not called")
	return ""
}
