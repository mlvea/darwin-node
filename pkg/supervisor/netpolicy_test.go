package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"golang.org/x/sys/unix"
)

func socketpairConns(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	return fdUnixConn(t, fds[0]), fdUnixConn(t, fds[1])
}

func fdUnixConn(t *testing.T, fd int) *net.UnixConn {
	t.Helper()
	f := os.NewFile(uintptr(fd), "ctrl")
	c, err := net.FileConn(f)
	if closeErr := f.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		t.Fatalf("conn type %T", c)
	}
	return uc
}

func startPair(t *testing.T, opt func(*Server)) (*Server, *fake.Runtime, *Client) {
	t.Helper()
	rt := fake.New()
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		Slot:          0,
		RT:            rt,
		BinaryVersion: "test",
		Deadman:       time.Hour,
	}
	s.uid = os.Getuid()
	s.major = ProtocolMajor
	s.minor = ProtocolMinor
	s.version = "test"
	s.started = time.Now()
	s.exit = make(chan struct{})
	s.ctx = ctx
	if opt != nil {
		opt(s)
	}
	s.mu.Lock()
	s.hideFloor = s.HideNetPolicyFloor
	s.dropPush = s.DropPushNetPolicy
	s.mu.Unlock()
	left, right := socketpairConns(t)
	done := make(chan struct{})
	go func() {
		s.serveConn(left)
		close(done)
	}()
	c := handshakePair(t, right)
	t.Cleanup(func() {
		cancel()
		_, _ = s.stopVM(context.Background(), 0)
		_ = c.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("serveConn did not return")
		}
	})
	return s, rt, c
}

func handshakePair(t *testing.T, conn *net.UnixConn) *Client {
	t.Helper()
	hello, err := readMsg(conn)
	if err != nil {
		t.Fatal(err)
	}
	if hello.Op != opHello {
		t.Fatalf("op %s", hello.Op)
	}
	major := WireMajor
	if err := writeMsg(conn, message{
		Op:            opHello,
		ProtocolMajor: ProtocolMajor,
		ProtocolMinor: ProtocolMinor,
		Role:          "agent",
		Slot:          hello.Slot,
		WireMajor:     &major,
		WireMinor:     WireMinor,
		Capabilities:  defaultCapabilities(),
	}); err != nil {
		t.Fatal(err)
	}
	ack, err := readMsg(conn)
	if err != nil {
		t.Fatal(err)
	}
	if !ack.OK {
		t.Fatalf("handshake: %s", ack.Err)
	}
	c := &Client{
		conn:      conn,
		raw:       conn,
		peerMajor: hello.ProtocolMajor,
		slot:      hello.Slot,
		hs:        handshakeFromMessage(hello),
	}
	c.noteNetPolicyFloorFromHello(hello)
	return c
}

func snapRaw(t *testing.T, gen int64, pod string) []byte {
	t.Helper()
	snap := netpolicy.Snapshot{
		Version:     netpolicy.SchemaVersion,
		Generation:  gen,
		Pod:         netpolicy.PodRef{Namespace: "ns", Name: pod, UID: "uid-1"},
		Egress:      netpolicy.EgressAllow{Mode: netpolicy.EgressAllowPublic, Rules: []netpolicy.AllowRule{}},
		ClusterDNS:  netpolicy.DNSRecords{},
		ServiceVIPs: netpolicy.ServiceVIPMap{},
		DeniedCIDRs: netpolicy.DefaultDeniedCIDRs(),
	}
	snap.SumHash()
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNetPolicyRoundTripOverSocketpair(t *testing.T) {
	s, rt, c := startPair(t, nil)
	if !c.Handshake().Allows(CapNetPolicy) {
		t.Fatal("default hello omitted netpolicy")
	}
	ctx := context.Background()
	if _, err := c.PushNetPolicy(ctx, snapRaw(t, 1, "pod")); !errors.Is(err, ErrNoVM) {
		t.Fatalf("push before start: %v", err)
	}
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	raw := snapRaw(t, 1, "pod")
	got, err := c.PushNetPolicy(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != "applied" || got.Generation != 1 || got.Hash == "" {
		t.Fatalf("result %+v", got)
	}
	applies := rt.NetPolicyApplies("uid-1")
	if len(applies) != 1 || applies[0].Generation != 1 || applies[0].Pod.Name != "pod" {
		t.Fatalf("applied %+v", applies)
	}
	if s.NetPolicyAccepts() != 1 || s.NetPolicyApplies() != 1 {
		t.Fatalf("accepts %d applies %d", s.NetPolicyAccepts(), s.NetPolicyApplies())
	}
}

func TestNetPolicyGenerationIsMonotonic(t *testing.T) {
	s, rt, c := startPair(t, nil)
	ctx := context.Background()
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	first := snapRaw(t, 1, "pod")
	if _, err := c.PushNetPolicy(ctx, first); err != nil {
		t.Fatal(err)
	}
	same, err := c.PushNetPolicy(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if same.Result != "same-hash" {
		t.Fatalf("same-hash result %q", same.Result)
	}
	if s.NetPolicyApplies() != 1 {
		t.Fatalf("same-hash applied again: %d", s.NetPolicyApplies())
	}
	again := snapRaw(t, 2, "pod")
	got, err := c.PushNetPolicy(ctx, again)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != "applied" || got.Generation != 2 {
		t.Fatalf("higher generation %+v", got)
	}
	if len(rt.NetPolicyApplies("uid-1")) != 2 {
		t.Fatalf("applies %+v", rt.NetPolicyApplies("uid-1"))
	}
	stale, err := c.PushNetPolicy(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Result != "stale" || stale.Generation != 2 {
		t.Fatalf("stale %+v", stale)
	}
	if s.NetPolicyApplies() != 2 {
		t.Fatalf("stale applied: %d", s.NetPolicyApplies())
	}
	changed := snapRaw(t, 2, "other")
	if _, err := c.PushNetPolicy(ctx, changed); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("generation reuse: %v", err)
	}
	if s.NetPolicyApplies() != 2 || len(rt.NetPolicyApplies("uid-1")) != 2 {
		t.Fatal("conflict advanced the floor")
	}
	if s.NetPolicyAccepts() != 4 {
		t.Fatalf("accepts %d, want 4", s.NetPolicyAccepts())
	}
}

func TestNetPolicyOversizeRejected(t *testing.T) {
	_, _, c := startPair(t, nil)
	ctx := context.Background()
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, MaxNetPolicyBytes+3)
	raw[0] = '"'
	raw[len(raw)-1] = '"'
	for i := 1; i < len(raw)-1; i++ {
		raw[i] = 'x'
	}
	if _, err := c.PushNetPolicy(ctx, raw); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("oversize: %v", err)
	}
	big := message{Op: opPushNetPolicy, NetPolicy: raw}
	if _, err := c.call(ctx, big); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("server oversize: %v", err)
	}
}

func TestNetPolicyCapabilityMissing(t *testing.T) {
	s, _, c := startPair(t, func(srv *Server) {
		srv.SetCapabilities([]string{CapHeartbeat, CapPause})
	})
	if c.Handshake().Allows(CapNetPolicy) {
		t.Fatal("restricted supervisor advertised netpolicy")
	}
	if _, err := c.PushNetPolicy(context.Background(), snapRaw(t, 1, "pod")); !errors.Is(err, ErrNetPolicyUnsupported) {
		t.Fatalf("missing cap: %v", err)
	}
	if s.NetPolicyAccepts() != 0 {
		t.Fatal("missing capability still reached the server")
	}
}

func TestNetPolicyApplyFailureDoesNotAdvance(t *testing.T) {
	s, rt, c := startPair(t, nil)
	ctx := context.Background()
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	rt.SetNetPolicyFail(errors.New("boom"))
	if _, err := c.PushNetPolicy(ctx, snapRaw(t, 1, "pod")); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("apply failure: %v", err)
	}
	if s.NetPolicyApplies() != 0 {
		t.Fatal("failed apply advanced generation")
	}
	rt.SetNetPolicyFail(nil)
	got, err := c.PushNetPolicy(ctx, snapRaw(t, 1, "pod"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != "applied" {
		t.Fatalf("retry %+v", got)
	}
}

func TestNetPolicyFloorResetsWhenVMStops(t *testing.T) {
	s, rt, c := startPair(t, nil)
	ctx := context.Background()
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PushNetPolicy(ctx, snapRaw(t, 4, "pod")); err != nil {
		t.Fatal(err)
	}
	if err := c.StopVM(ctx, 0); err != nil {
		t.Fatal(err)
	}
	left, right := socketpairConns(t)
	done := make(chan struct{})
	go func() {
		s.serveConn(left)
		close(done)
	}()
	defer func() {
		_ = right.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("second serveConn did not return")
		}
	}()
	c2 := handshakePair(t, right)
	defer func() { _ = c2.Close() }()
	if _, err := c2.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-2", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	got, err := c2.PushNetPolicy(ctx, snapRaw(t, 1, "pod"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != "applied" || got.Generation != 1 {
		t.Fatalf("after stop %+v", got)
	}
	if len(rt.NetPolicyApplies("uid-1")) != 1 {
		t.Fatalf("new vm applies %+v", rt.NetPolicyApplies("uid-1"))
	}
}

func TestDecodeNetPolicyRejectsStrictly(t *testing.T) {
	good := snapRaw(t, 1, "pod")
	if _, err := DecodeNetPolicy(good); err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(good, &obj); err != nil {
		t.Fatal(err)
	}
	obj["extra"] = true
	extra, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeNetPolicy(extra); err == nil {
		t.Fatal("unknown field accepted")
	}
	delete(obj, "extra")
	delete(obj, "denied_cidrs")
	missing, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeNetPolicy(missing); err == nil {
		t.Fatal("missing key accepted")
	}
	obj["denied_cidrs"] = []string{}
	obj["hash"] = "0000"
	bad, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeNetPolicy(bad); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("bad hash: %v", err)
	}
	trailing := append(append([]byte{}, good...), '{', '}')
	if _, err := DecodeNetPolicy(trailing); err == nil {
		t.Fatal("trailing data accepted")
	}
	over := make([]byte, MaxNetPolicyBytes+1)
	if _, err := DecodeNetPolicy(over); !errors.Is(err, ErrNetPolicy) {
		t.Fatalf("oversize decode: %v", err)
	}
}
