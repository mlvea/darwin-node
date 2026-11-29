package simvz

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/vzcontract"

	"golang.org/x/sys/unix"
)

func TestHardwareSchemaAgainstSimVZ(t *testing.T) {
	tr, err := vzcontract.LoadHWTrace(vzcontract.ExampleHWTracePath())
	if err != nil {
		t.Fatal(err)
	}
	if err := vzcontract.CheckTransitions(t, simFactory, tr); err != nil {
		t.Fatal(err)
	}
	if tr.Vsock.SOSndBuf != VsockSndBuf || tr.Vsock.SORcvBuf != VsockRcvBuf {
		t.Fatalf("trace buffers %d/%d, sim requests %d/%d", tr.Vsock.SOSndBuf, tr.Vsock.SORcvBuf, VsockSndBuf, VsockRcvBuf)
	}
	if err := observeShutWR(tr.Vsock.ShutWR); err != nil {
		t.Fatal(err)
	}
	if err := observeWriteAfterCrash(t, tr.Vsock.WriteAfterGuestKill); err != nil {
		t.Fatal(err)
	}
}

func TestTransitionVerifierRejectsUnknownOrdering(t *testing.T) {
	tr, err := vzcontract.LoadHWTrace(vzcontract.ExampleHWTracePath())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i, trn := range tr.Transitions {
		if trn.Action != "stop" || trn.Order != vzcontract.OrderKVOBeforeCompletion {
			continue
		}
		cbs := append([]vzcontract.Event(nil), trn.Callbacks...)
		last := len(cbs) - 1
		cbs[last], cbs[last-1] = cbs[last-1], cbs[last]
		tr.Transitions[i].Callbacks = cbs
		found = true
		break
	}
	if !found {
		t.Fatal("example trace has no kvo-before stop")
	}
	if err := vzcontract.CheckTransitions(t, simFactory, tr); err == nil {
		t.Fatal("verifier accepted an ordering this Order does not produce")
	}
}

func TestTransitionVerifierForbidsWhatSimVZAllows(t *testing.T) {
	tr, err := vzcontract.LoadHWTrace(vzcontract.ExampleHWTracePath())
	if err != nil {
		t.Fatal(err)
	}
	tr.Transitions = nil
	tr.Rejected = []vzcontract.Rejected{{
		PreState:      "Stopped",
		Action:        "start",
		NSErrorDomain: vzcontract.DomainVZ,
		NSErrorCode:   vzcontract.CodeInvalidVirtualMachineState,
		Name:          vzcontract.NameInvalidState,
	}}
	if err := vzcontract.CheckTransitions(t, simFactory, tr); err == nil {
		t.Fatal("start from Stopped was forbidden, but SimVZ allows it")
	}
}

func observeShutWR(want string) error {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	a := os.NewFile(uintptr(fds[0]), "shut-a")
	b := os.NewFile(uintptr(fds[1]), "shut-b")
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	host, err := net.FileConn(a)
	if err != nil {
		return err
	}
	defer func() { _ = host.Close() }()
	peer, err := net.FileConn(b)
	if err != nil {
		return err
	}
	defer func() { _ = peer.Close() }()
	uc, ok := host.(*net.UnixConn)
	if !ok {
		return errors.New("vsock stand-in is not a unix conn")
	}
	if err := uc.CloseWrite(); err != nil {
		return err
	}
	buf := make([]byte, 8)
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	n, err := peer.Read(buf)
	if n != 0 || !errors.Is(err, io.EOF) {
		return errors.New("SHUT_WR did not make the peer read return EOF")
	}
	if want != "peer_read_eof" {
		return errors.New("trace shut_wr is not peer_read_eof")
	}
	return nil
}

func observeWriteAfterCrash(t *testing.T, allowed []string) error {
	t.Helper()
	ctx := context.Background()
	rt := newRT(t, Options{})
	m := mustMachine(t, rt, "killwrite")
	if err := m.Start(ctx); err != nil {
		return err
	}
	conn, err := m.Connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := m.Crash(); err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, err = conn.Write([]byte{1})
	name := writeErrno(err)
	if name == "" {
		return errors.New("write after guest kill did not fail with a recorded errno")
	}
	for _, want := range allowed {
		if name == want {
			return nil
		}
	}
	return errors.New("write after guest kill returned " + name + ", not in the trace")
}

func writeErrno(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, syscall.EPIPE):
		return "EPIPE"
	case errors.Is(err, syscall.ECONNRESET):
		return "ECONNRESET"
	case errors.Is(err, io.ErrClosedPipe):
		return "closed_pipe"
	default:
		return ""
	}
}
