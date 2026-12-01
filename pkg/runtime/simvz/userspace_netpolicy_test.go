package simvz

import (
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"

	"go.uber.org/goleak"
)

// countDialer records host dials the gateway opens for permitted flows.
// A deny must not call it. The guest TCP handshake finishes inside the
// stack before this dial, so a caller waits for the address.
type countDialer struct {
	mu    sync.Mutex
	addrs []string
	conns []net.Conn
}

func (d *countDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	a, b := net.Pipe()
	d.mu.Lock()
	d.conns = append(d.conns, a)
	d.addrs = append(d.addrs, address)
	d.mu.Unlock()
	return b, nil
}

func (d *countDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.addrs)
}

func (d *countDialer) wait(t *testing.T, n int) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		if len(d.addrs) >= n {
			last := d.addrs[len(d.addrs)-1]
			d.mu.Unlock()
			return last
		}
		d.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("dialer calls %d, want at least %d", d.count(), n)
	return ""
}

func (d *countDialer) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		_ = c.Close()
	}
}

func ctrlSockDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dn")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func egressSnap(t *testing.T, gen int64, mode string) netpolicy.Snapshot {
	t.Helper()
	snap := netpolicy.Snapshot{
		Version:     netpolicy.SchemaVersion,
		Generation:  gen,
		Pod:         netpolicy.PodRef{Namespace: "ns", Name: "pod", UID: "uid-1"},
		Egress:      netpolicy.EgressAllow{Mode: mode, Rules: []netpolicy.AllowRule{}},
		ClusterDNS:  netpolicy.DNSRecords{},
		ServiceVIPs: netpolicy.ServiceVIPMap{},
		DeniedCIDRs: netpolicy.DefaultDeniedCIDRs(),
	}
	snap.SumHash()
	return snap
}

func serveSim(t *testing.T, dir string, rt *Runtime) *supervisor.Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	srv := &supervisor.Server{
		Slot:          0,
		RunDir:        dir,
		RT:            rt,
		BinaryVersion: "sv-sim",
		Deadman:       time.Hour,
	}
	done := make(chan struct{})
	var serveErr error
	go func() {
		serveErr = srv.Serve(ctx)
		close(done)
	}()
	path := supervisor.SocketPath(dir, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Errorf("supervisor did not exit: %v", serveErr)
				}
			})
			return srv
		}
		select {
		case <-done:
			t.Fatalf("supervisor exited: %v", serveErr)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	t.Fatalf("socket %s did not appear", path)
	return nil
}

// TestStartVMUserspaceEnforcesDenyThenRepush drives one pod through
// StartVM with the userspace gateway on SimVZ. A deny snapshot pushed
// at adopt must reset a public dial and must not open a host socket.
// A later generation must be pushed again and must allow that dial.
func TestStartVMUserspaceEnforcesDenyThenRepush(t *testing.T) {
	leaks := goleak.IgnoreCurrent()
	before := fdBefore(t)
	t.Cleanup(func() {
		goleak.VerifyNone(t, leaks)
		fdBack(t, before)
	})

	dir := ctrlSockDir(t)
	dials := &countDialer{}
	t.Cleanup(dials.close)
	rt := New(Options{Dir: t.TempDir()})
	rt.SetUserspaceGateway(true)
	rt.mu.Lock()
	rt.usDial = dials
	rt.mu.Unlock()
	srv := serveSim(t, dir, rt)

	agent := supervised.New(supervised.Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        Name,
		BinaryVersion:    "sv-sim",
		UserspaceNetwork: true,
		Dial: func(ctx context.Context, slot int) (*supervisor.Client, error) {
			return supervisor.Dial(ctx, supervisor.SocketPath(dir, slot), "sv-sim", slot)
		},
	})
	ctx := context.Background()
	spec := spec("pod")
	spec.ID = types.MachineID{Namespace: "ns", Name: "pod", UID: "uid-1"}
	spec.MAC = "02:00:00:00:00:21"
	if err := agent.Publish(ctx, egressSnap(t, 1, netpolicy.EgressDeny)); err != nil {
		t.Fatal(err)
	}
	m, err := agent.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Stop(context.Background(), 0) })
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if srv.NetPolicyApplies() != 1 {
		t.Fatalf("adopt applies %d", srv.NetPolicyApplies())
	}

	rt.mu.Lock()
	if len(rt.machines) != 1 {
		rt.mu.Unlock()
		t.Fatalf("machines %d", len(rt.machines))
	}
	mm := rt.machines[0]
	rt.mu.Unlock()
	mac, err := net.ParseMAC(spec.MAC)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := GuestNIC(mm, mac)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guest.Close() })
	dhcpCtx, dhcpCancel := context.WithTimeout(ctx, 3*time.Second)
	if _, err := guest.DHCP(dhcpCtx); err != nil {
		dhcpCancel()
		t.Fatal(err)
	}
	dhcpCancel()

	denyCtx, denyCancel := context.WithTimeout(ctx, time.Second)
	_, err = guest.DialTCP(denyCtx, net.ParseIP("192.0.2.1"), 80)
	denyCancel()
	if err == nil || !strings.Contains(err.Error(), "reset") {
		t.Fatalf("egress deny dial: %v", err)
	}
	if dials.count() != 0 {
		t.Fatalf("deny opened %d host sockets", dials.count())
	}

	if err := agent.Publish(ctx, egressSnap(t, 2, netpolicy.EgressAllowPublic)); err != nil {
		t.Fatal(err)
	}
	if srv.NetPolicyApplies() != 2 {
		t.Fatalf("re-push applies %d", srv.NetPolicyApplies())
	}
	allowCtx, allowCancel := context.WithTimeout(ctx, 3*time.Second)
	defer allowCancel()
	conn, err := guest.DialTCP(allowCtx, net.ParseIP("192.0.2.1"), 80)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if got := dials.wait(t, 1); got != "192.0.2.1:80" {
		t.Fatalf("re-push dialed %q", got)
	}
	if dials.count() != 1 {
		t.Fatalf("re-push dials %d", dials.count())
	}
}
