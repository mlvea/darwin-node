package supervised

import (
	"context"
	"testing"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/supervisor"
)

// TestAgentRestartAppliesChangedPolicyAboveFloor is BH-2 at the ctrl.sock
// boundary. The supervisor has already accepted a later generation. The
// restarted agent publishes the current policy at generation 1. That push
// must land above the floor, and the VM must stay up.
func TestAgentRestartAppliesChangedPolicyAboveFloor(t *testing.T) {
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
	later := policySnap(5)
	later.Egress.Mode = netpolicy.EgressDeny
	later.SumHash()
	if err := rt.Publish(ctx, later); err != nil {
		t.Fatal(err)
	}
	if h.srv.NetPolicyApplies() != 2 {
		t.Fatalf("floor applies %d", h.srv.NetPolicyApplies())
	}
	m.(*machine).dropConn()

	next := userspaceRT(dir, dialPath(dir))
	current := policySnap(1)
	current.ClusterDNS = netpolicy.DNSRecords{{
		Name: "web.ns.svc.cluster.local", ClusterIP: "10.96.0.20",
	}}
	current.SumHash()
	if err := next.Publish(ctx, current); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	if h.rt.Running() != 1 {
		t.Fatal("recover stopped the vm")
	}
	applies := h.rt.NetPolicyApplies("uid-1")
	if len(applies) == 0 {
		t.Fatal("no snapshot applied")
	}
	last := applies[len(applies)-1]
	if last.Hash != current.Hash || last.Generation <= 5 {
		t.Fatalf("enforced gen %d hash %s, want gen > 5 hash %s", last.Generation, last.Hash, current.Hash)
	}
}

// TestAgentRestartReplacesGenerationOne is the common restart: the only
// accepted snapshot is generation 1, and the new policy is also numbered 1.
func TestAgentRestartReplacesGenerationOne(t *testing.T) {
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
	m.(*machine).dropConn()

	next := userspaceRT(dir, dialPath(dir))
	changed := policySnap(1)
	changed.Egress.Mode = netpolicy.EgressDeny
	changed.SumHash()
	if err := next.Publish(ctx, changed); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	applies := h.rt.NetPolicyApplies("uid-1")
	if len(applies) < 2 {
		t.Fatalf("applies %d, policy B was not installed", len(applies))
	}
	last := applies[len(applies)-1]
	if last.Hash != changed.Hash || last.Egress.Mode != netpolicy.EgressDeny || last.Generation <= 1 {
		t.Fatalf("enforced %+v", last.Egress.Mode)
	}
	if h.rt.Running() != 1 {
		t.Fatal("vm stopped")
	}
}

// TestAgentRestartSameHashDoesNotReapply keeps a same-hash restart on the
// floor generation. Raising it would apply the body again.
func TestAgentRestartSameHashDoesNotReapply(t *testing.T) {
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
	later := policySnap(5)
	later.Egress.Mode = netpolicy.EgressDeny
	later.SumHash()
	if err := rt.Publish(ctx, later); err != nil {
		t.Fatal(err)
	}
	if h.srv.NetPolicyApplies() != 2 {
		t.Fatalf("floor applies %d", h.srv.NetPolicyApplies())
	}
	m.(*machine).dropConn()

	next := userspaceRT(dir, dialPath(dir))
	again := later
	again.Generation = 1
	again.SumHash()
	if again.Hash != later.Hash {
		t.Fatal("hash changed with generation")
	}
	if err := next.Publish(ctx, again); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	if h.srv.NetPolicyApplies() != 2 {
		t.Fatalf("same hash applied again: %d", h.srv.NetPolicyApplies())
	}
	if h.rt.Running() != 1 {
		t.Fatal("vm stopped")
	}
}

// TestAgentRestartWithoutFloorFieldStillApplies is a supervisor that
// advertises netpolicy and does not report the floor on hello.
func TestAgentRestartWithoutFloorFieldStillApplies(t *testing.T) {
	dir := socketRunDir(t)
	h := startNP(t, dir, func(srv *supervisor.Server) { srv.HideNetPolicyFloor = true })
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
	m.(*machine).dropConn()

	next := userspaceRT(dir, dialPath(dir))
	changed := policySnap(1)
	changed.Egress.Mode = netpolicy.EgressDeny
	changed.SumHash()
	if err := next.Publish(ctx, changed); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	applies := h.rt.NetPolicyApplies("uid-1")
	if len(applies) < 2 {
		t.Fatalf("applies %d, policy B was not installed", len(applies))
	}
	last := applies[len(applies)-1]
	if last.Hash != changed.Hash || last.Generation <= 1 {
		t.Fatalf("enforced gen %d hash %s", last.Generation, last.Hash)
	}
	if h.rt.Running() != 1 {
		t.Fatal("vm stopped")
	}
}

// TestAgentRestartWithoutFloorFieldRaisesAboveStale is the same omission
// after the supervisor has already accepted a later generation. The stale
// reply names that floor, and the next push lands above it.
func TestAgentRestartWithoutFloorFieldRaisesAboveStale(t *testing.T) {
	dir := socketRunDir(t)
	h := startNP(t, dir, func(srv *supervisor.Server) { srv.HideNetPolicyFloor = true })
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
	later := policySnap(5)
	later.Egress.Mode = netpolicy.EgressDeny
	later.SumHash()
	if err := rt.Publish(ctx, later); err != nil {
		t.Fatal(err)
	}
	m.(*machine).dropConn()

	next := userspaceRT(dir, dialPath(dir))
	current := policySnap(1)
	current.ClusterDNS = netpolicy.DNSRecords{{
		Name: "web.ns.svc.cluster.local", ClusterIP: "10.96.0.20",
	}}
	current.SumHash()
	if err := next.Publish(ctx, current); err != nil {
		t.Fatal(err)
	}
	got, err := next.Recover(ctx, []supervisor.PodPresence{{
		Namespace: "ns", Name: "pod", UID: "uid-1", Found: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("recovered %d", len(got))
	}
	t.Cleanup(func() { _ = got[0].Stop(context.Background(), 0) })
	applies := h.rt.NetPolicyApplies("uid-1")
	if len(applies) == 0 {
		t.Fatal("no snapshot applied")
	}
	last := applies[len(applies)-1]
	if last.Hash != current.Hash || last.Generation <= 5 {
		t.Fatalf("enforced gen %d hash %s, want gen > 5 hash %s", last.Generation, last.Hash, current.Hash)
	}
	if h.rt.Running() != 1 {
		t.Fatal("vm stopped")
	}
}
