package vz

import (
	"os"
	"runtime"
	"runtime/debug"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNICFilesSurviveGCAndCloseOnce(t *testing.T) {
	nic, err := newNICSocketpair(256*1024, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	vm, host := nicRawFDs(t, nic)
	forceGC()
	if !fdOpen(vm) || !fdOpen(host) {
		t.Fatal("socketpair closed while nicFiles is still held")
	}
	if err := unix.Send(vm, []byte("frame"), 0); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, err := unix.Read(host, buf)
	if err != nil || n != 5 || string(buf[:n]) != "frame" {
		t.Fatalf("read %d %v %q", n, err, buf[:n])
	}
	nic.Close()
	if fdOpen(vm) || fdOpen(host) {
		t.Fatal("socketpair still open after Close")
	}
	reused := reuseFDs(t, vm, host)
	nic.Close()
	for _, f := range reused {
		if _, err := f.Write([]byte{}); err != nil {
			t.Fatalf("second Close closed reused fd %d: %v", f.Fd(), err)
		}
	}
}

func TestOSFileFinalizerClosesUnreferencedFD(t *testing.T) {
	fd := unreferencedFileFD(t)
	forceGC()
	deadline := 0
	for fdOpen(fd) && deadline < 20 {
		forceGC()
		deadline++
	}
	if fdOpen(fd) {
		t.Fatal("unreferenced *os.File finalizer did not close the descriptor")
	}
}

func nicRawFDs(t *testing.T, nic *nicFiles) (vm, host int) {
	t.Helper()
	vm = rawFD(t, nic.vm)
	host = rawFD(t, nic.host)
	return vm, host
}

func rawFD(t *testing.T, f *os.File) int {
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

func unreferencedFileFD(t *testing.T) int {
	t.Helper()
	f, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	fd := rawFD(t, f)
	runtime.KeepAlive(f)
	return fd
}

func forceGC() {
	runtime.GC()
	debug.FreeOSMemory()
	runtime.GC()
}

func fdOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil
}

func reuseFDs(t *testing.T, want ...int) []*os.File {
	t.Helper()
	need := map[int]bool{}
	for _, fd := range want {
		need[fd] = true
	}
	var held []*os.File
	t.Cleanup(func() {
		for _, f := range held {
			_ = f.Close()
		}
	})
	for len(need) > 0 && len(held) < 256 {
		f, err := os.OpenFile("/dev/null", os.O_RDWR, 0)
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
