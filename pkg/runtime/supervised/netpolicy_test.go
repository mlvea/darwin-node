package supervised

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"
)

type npHarness struct {
	t      *testing.T
	srv    *supervisor.Server
	rt     *fake.Runtime
	dir    string
	cancel context.CancelFunc
	done   chan struct{}
}

func startNP(t *testing.T, dir string, opt func(*supervisor.Server)) *npHarness {
	t.Helper()
	if dir == "" {
		dir = socketRunDir(t)
	}
	frt := fake.New()
	ctx, cancel := context.WithCancel(context.Background())
	srv := &supervisor.Server{
		Slot:          0,
		RunDir:        dir,
		RT:            frt,
		BinaryVersion: "sv-old",
		Deadman:       time.Hour,
	}
	if opt != nil {
		opt(srv)
	}
	h := &npHarness{t: t, srv: srv, rt: frt, dir: dir, cancel: cancel, done: make(chan struct{})}
	var serveErr error
	go func() {
		serveErr = srv.Serve(ctx)
		close(h.done)
	}()
	path := supervisor.SocketPath(dir, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-h.done:
			t.Fatalf("supervisor exited before the socket appeared: %v", serveErr)
		default:
		}
		if _, err := os.Stat(path); err == nil {
			t.Cleanup(h.stop)
			return h
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	t.Fatalf("socket %s did not appear", path)
	return nil
}

func (h *npHarness) stop() {
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		h.t.Errorf("supervisor did not exit")
	}
}

func (h *npHarness) waitExit(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not exit")
	}
}

func userspaceRT(dir string, dial func(context.Context, int) (*supervisor.Client, error)) *Runtime {
	return New(Options{
		RunDir:           dir,
		Slots:            1,
		Deadman:          time.Hour,
		VMRuntime:        types.RuntimeFake,
		BinaryVersion:    "agent-new",
		UserspaceNetwork: true,
		Dial:             dial,
	})
}

func dialPath(dir string) func(context.Context, int) (*supervisor.Client, error) {
	return func(ctx context.Context, slot int) (*supervisor.Client, error) {
		return supervisor.Dial(ctx, supervisor.SocketPath(dir, slot), "agent-new", slot)
	}
}

func policySnap(gen int64) netpolicy.Snapshot {
	snap := netpolicy.Snapshot{
		Version:     netpolicy.SchemaVersion,
		Generation:  gen,
		Pod:         netpolicy.PodRef{Namespace: "ns", Name: "pod", UID: "uid-1"},
		Egress:      netpolicy.EgressAllow{Mode: netpolicy.EgressAllowPublic, Rules: []netpolicy.AllowRule{}},
		ClusterDNS:  netpolicy.DNSRecords{},
		ServiceVIPs: netpolicy.ServiceVIPMap{},
		DeniedCIDRs: netpolicy.DefaultDeniedCIDRs(),
	}
	snap.SumHash()
	return snap
}

func TestUserspaceStartRefusesMissingNetPolicyCap(t *testing.T) {
	dir := socketRunDir(t)
	h := startNP(t, dir, func(srv *supervisor.Server) {
		srv.SetCapabilities([]string{supervisor.CapHeartbeat, supervisor.CapPause})
	})
	rt := userspaceRT(dir, dialPath(dir))
	m, err := rt.Create(context.Background(), podSpec())
	if err != nil {
		t.Fatal(err)
	}
	err = m.Start(context.Background())
	if !errors.Is(err, supervisor.ErrNetPolicyUnsupported) {
		t.Fatalf("start: %v", err)
	}
	if h.rt.Starts() != 0 {
		t.Fatalf("vm starts %d", h.rt.Starts())
	}
	if h.srv.NetPolicyAccepts() != 0 {
		t.Fatal("push was sent without the capability")
	}
	if err := m.Stop(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

func TestNetPolicyRepushAfterAdoptAndSupervisorRestart(t *testing.T) {
	dir := socketRunDir(t)
	h := startNP(t, dir, nil)
	rt := userspaceRT(dir, dialPath(dir))
	ctx := context.Background()
	if err := rt.Publish(ctx, policySnap(1)); err != nil {
		t.Fatal(err)
	}
	m, err := rt.Create(ctx, podSpec())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if h.srv.NetPolicyAccepts() != 1 || h.srv.NetPolicyApplies() != 1 {
		t.Fatalf("start accepts %d applies %d", h.srv.NetPolicyAccepts(), h.srv.NetPolicyApplies())
	}
	if len(h.rt.NetPolicyApplies("uid-1")) != 1 {
		t.Fatalf("gateway applies %+v", h.rt.NetPolicyApplies("uid-1"))
	}
	m.(*machine).dropConn()
	got, err := rt.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	if h.srv.NetPolicyAccepts() != 2 || h.srv.NetPolicyApplies() != 1 {
		t.Fatalf("adopt accepts %d applies %d", h.srv.NetPolicyAccepts(), h.srv.NetPolicyApplies())
	}
	if len(h.rt.NetPolicyApplies("uid-1")) != 1 {
		t.Fatal("same-hash adopt applied the snapshot again")
	}
	if err := got[0].Stop(ctx, 0); err != nil {
		t.Fatal(err)
	}
	h.waitExit(t)
	h2 := startNP(t, dir, nil)
	m2, err := rt.Create(ctx, podSpec())
	if err != nil {
		t.Fatal(err)
	}
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if h2.srv.NetPolicyAccepts() != 1 || h2.srv.NetPolicyApplies() != 1 {
		t.Fatalf("restart accepts %d applies %d", h2.srv.NetPolicyAccepts(), h2.srv.NetPolicyApplies())
	}
	if gotResult := h2.srv.NetPolicyApplies(); gotResult != 1 {
		t.Fatal(gotResult)
	}
	if err := m2.Stop(ctx, 0); err != nil {
		t.Fatal(err)
	}
}

func TestUserspaceRecoverHoldsWhenNetPolicyMissing(t *testing.T) {
	dir := socketRunDir(t)
	h := startNP(t, dir, func(srv *supervisor.Server) {
		srv.SetCapabilities([]string{supervisor.CapHeartbeat, supervisor.CapPause})
	})
	nat := New(Options{
		RunDir:        dir,
		Slots:         1,
		Deadman:       time.Hour,
		VMRuntime:     types.RuntimeFake,
		BinaryVersion: "agent-new",
		Dial:          dialPath(dir),
	})
	m, err := nat.Create(context.Background(), podSpec())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.(*machine).dropConn()
	if h.rt.Running() != 1 {
		t.Fatalf("running %d", h.rt.Running())
	}
	rec := &recordSkew{}
	rt := userspaceRT(dir, dialPath(dir))
	rt.SetSkewControl(rec)
	t.Cleanup(func() { rt.WaitSkew(3 * time.Second) })
	got, err := rt.Recover(context.Background(), []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("recovered %d machines", len(got))
	}
	if h.rt.Running() != 1 {
		t.Fatal("hold stopped the vm")
	}
	if rec.holdCount() != 1 || !strings.Contains(rec.reason(), "does not advertise netpolicy") {
		t.Fatalf("hold %q", rec.reason())
	}
	time.Sleep(150 * time.Millisecond)
	if rec.releaseCount() != 0 {
		t.Fatal("hold released while the supervisor was still running")
	}
	if _, err := rt.Create(context.Background(), podSpec()); err == nil {
		t.Fatal("slot was free under a live vm")
	}
	h.cancel()
	h.waitExit(t)
	rt.WaitSkew(3 * time.Second)
}
