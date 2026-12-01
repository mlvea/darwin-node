package simvz

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"

	"go.uber.org/goleak"
)

// TestAgentRestartEnforcesChangedPolicyOnSimVZ is BH-2. Policy A is
// applied, the agent is replaced, and policy B is published at generation
// 1 the way a restarted compiler numbers its first emit. The still-running
// supervisor must enforce B: a public dial that A refused must succeed.
func TestAgentRestartEnforcesChangedPolicyOnSimVZ(t *testing.T) {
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

	dial := func(ctx context.Context, slot int) (*supervisor.Client, error) {
		return supervisor.Dial(ctx, supervisor.SocketPath(dir, slot), "sv-sim", slot)
	}
	agent := supervised.New(supervised.Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        Name,
		BinaryVersion:    "sv-sim",
		UserspaceNetwork: true,
		Dial:             dial,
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
		t.Fatalf("first apply count %d", srv.NetPolicyApplies())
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
		t.Fatalf("policy A dial: %v", err)
	}

	// The restarted agent has an empty compiler counter, so B is generation 1.
	next := supervised.New(supervised.Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        Name,
		BinaryVersion:    "sv-sim",
		UserspaceNetwork: true,
		Dial:             dial,
	})
	if err := next.Publish(ctx, egressSnap(t, 1, netpolicy.EgressAllowPublic)); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d machines; policy B was not adopted", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	if srv.NetPolicyApplies() < 2 {
		t.Fatalf("supervisor applies %d, want policy B applied above the floor", srv.NetPolicyApplies())
	}
	if rt.Running() != 1 {
		t.Fatalf("running %d; recover stopped the VM instead of enforcing B", rt.Running())
	}
	allowCtx, allowCancel := context.WithTimeout(ctx, 3*time.Second)
	defer allowCancel()
	conn, err := guest.DialTCP(allowCtx, net.ParseIP("192.0.2.1"), 80)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if gotAddr := dials.wait(t, 1); gotAddr != "192.0.2.1:80" {
		t.Fatalf("policy B dialed %q", gotAddr)
	}
}
