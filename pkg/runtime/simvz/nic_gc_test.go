package simvz

import (
	"context"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/mlvea/darwin-node/pkg/types"

	"golang.org/x/sys/unix"
)

func TestNICStaysOpenAcrossGCUntilStop(t *testing.T) {
	before := fdBefore(t)
	t.Cleanup(func() { fdBack(t, before) })
	rt := newRT(t, Options{Faults: Faults{HoldAgent: true}})
	created, err := rt.Create(context.Background(), types.VMSpec{
		ID:         types.MachineID{Namespace: "default", Name: "nic-gc", UID: "nic-gc"},
		AgentToken: "tok",
		MAC:        "02:00:00:00:00:21",
	})
	if err != nil {
		t.Fatal(err)
	}
	m := created.(*machine)
	t.Cleanup(func() { m.shutdown() })
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	host, guest := runningNICFDs(t, m)
	forceNICGC()
	if !nicFDOpen(host) || !nicFDOpen(guest) {
		t.Fatal("NIC socketpair closed while the VM is running")
	}
	if err := unix.Send(guest, []byte("frame"), 0); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8)
	n, err := unix.Read(host, buf)
	if err != nil || string(buf[:n]) != "frame" {
		t.Fatalf("read %d %v %q", n, err, buf[:n])
	}
	if err := m.Stop(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if nicFDOpen(host) || nicFDOpen(guest) {
		t.Fatal("NIC socketpair still open after stop")
	}
	reused := reuseNICFDs(t, host, guest)
	if err := m.Stop(context.Background(), 0); err == nil {
		t.Fatal("second stop succeeded")
	}
	for _, f := range reused {
		if !nicFDOpen(int(f.Fd())) {
			t.Fatal("second stop closed a reused descriptor")
		}
		if _, err := f.Read(make([]byte, 1)); err != nil && err != io.EOF {
			t.Fatalf("second stop closed reused fd: %v", err)
		}
	}
}

func runningNICFDs(t *testing.T, m *machine) (host, guest int) {
	t.Helper()
	h, g := m.NetworkFiles()
	if h == nil || g == nil {
		t.Fatal("NIC is not open")
	}
	return oneFD(t, h), oneFD(t, g)
}

func oneFD(t *testing.T, f *os.File) int {
	t.Helper()
	sc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := sc.Control(func(fd uintptr) { n = int(fd) }); err != nil {
		t.Fatal(err)
	}
	return n
}

func forceNICGC() {
	runtime.GC()
	debug.FreeOSMemory()
	runtime.GC()
}

func nicFDOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil
}

func reuseNICFDs(t *testing.T, want ...int) []*os.File {
	t.Helper()
	need := map[int]struct{}{}
	for _, fd := range want {
		need[fd] = struct{}{}
	}
	var held []*os.File
	t.Cleanup(func() {
		for _, f := range held {
			_ = f.Close()
		}
	})
	for len(need) > 0 && len(held) < 256 {
		f, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, f)
		delete(need, int(f.Fd()))
	}
	if len(need) > 0 {
		t.Fatalf("could not reuse fds %v", need)
	}
	return held
}
