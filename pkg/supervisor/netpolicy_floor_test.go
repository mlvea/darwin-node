package supervisor

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime/fake"
)

func TestHelloReportsNetPolicyFloor(t *testing.T) {
	dir := socketRunDir(t)
	rt := fake.New()
	ctx, cancel := context.WithCancel(context.Background())
	srv := &Server{
		Slot:          0,
		RunDir:        dir,
		RT:            rt,
		BinaryVersion: "sv-test",
		Deadman:       time.Hour,
	}
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("supervisor did not exit")
		}
	})
	path := SocketPath(dir, 0)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		select {
		case <-done:
			t.Fatal("supervisor exited before listen")
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}

	c1, err := Dial(ctx, path, "sv-test", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c1.Close() })
	floor := c1.AcceptedNetPolicy()
	if !floor.Known || floor.Generation != 0 || floor.Hash != "" {
		t.Fatalf("initial floor %+v", floor)
	}
	if c1.Handshake().WireMinor != 0 {
		t.Fatalf("wire minor %d", c1.Handshake().WireMinor)
	}
	if _, err := c1.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	raw := snapRaw(t, 4, "pod")
	snap, err := DecodeNetPolicy(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c1.PushNetPolicy(ctx, raw); err != nil {
		t.Fatal(err)
	}
	_ = c1.Close()

	c2, err := Dial(ctx, path, "sv-test", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c2.Close() })
	floor = c2.AcceptedNetPolicy()
	if !floor.Known || floor.Generation != 4 || floor.Hash != snap.Hash {
		t.Fatalf("hello floor %+v, want gen 4 hash %s", floor, snap.Hash)
	}
	if c2.Handshake().WireMinor != 0 {
		t.Fatalf("wire minor %d", c2.Handshake().WireMinor)
	}
}

func TestHelloOmitsNetPolicyFloorWhenHidden(t *testing.T) {
	_, _, c := startPair(t, func(s *Server) { s.HideNetPolicyFloor = true })
	if c.AcceptedNetPolicy().Known {
		t.Fatal("hidden floor was visible")
	}
	if !c.Handshake().Allows(CapNetPolicy) {
		t.Fatal("capability was removed with the floor")
	}
	if c.Handshake().WireMinor != 0 {
		t.Fatalf("wire minor %d", c.Handshake().WireMinor)
	}
}

func TestHelloOmitsFloorWithoutNetPolicyCapability(t *testing.T) {
	_, _, c := startPair(t, func(s *Server) {
		s.SetCapabilities([]string{CapHeartbeat, CapPause})
	})
	if c.AcceptedNetPolicy().Known {
		t.Fatal("floor reported without the capability")
	}
}

func TestDropPushNetPolicyClosesWithoutRejecting(t *testing.T) {
	_, rt, c := startPair(t, func(s *Server) { s.DropPushNetPolicy = 1 })
	ctx := context.Background()
	if _, err := c.StartVM(ctx, StartRequest{Spec: spec(), BootID: "boot-1", HMACToken: "token-1"}); err != nil {
		t.Fatal(err)
	}
	_, err := c.PushNetPolicy(ctx, snapRaw(t, 1, "pod"))
	if err == nil {
		t.Fatal("expected a dropped connection")
	}
	if errors.Is(err, ErrNetPolicy) || errors.Is(err, ErrNetPolicyUnsupported) {
		t.Fatalf("drop classified as a rejection: %v", err)
	}
	if rt.Running() != 1 {
		t.Fatalf("running %d", rt.Running())
	}
}
