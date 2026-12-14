package fdhandoff

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

type countingConn struct {
	file   func() (*os.File, error)
	closes int
	closed bool
	orig   int
}

func (c *countingConn) File() (*os.File, error) { return c.file() }
func (c *countingConn) Close() error {
	c.closes++
	if c.closed {
		return fmt.Errorf("double close")
	}
	c.closed = true
	return unix.Close(c.orig)
}

func TestTakeDupsAndClosesNonDupingConnOnce(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	peer := os.NewFile(uintptr(fds[1]), "peer")
	t.Cleanup(func() { _ = peer.Close() })
	src := os.NewFile(uintptr(fds[0]), "src")
	conn := &countingConn{orig: fds[0], file: func() (*os.File, error) { return src, nil }}
	got, err := Take(conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = got.Close() })
	if conn.closes != 1 {
		t.Fatalf("closes %d", conn.closes)
	}
	if _, err := unix.Write(int(got.Fd()), []byte("x")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := peer.Read(buf); err != nil || buf[0] != 'x' {
		t.Fatalf("peer %v %q", err, buf)
	}
	if fdOpen(fds[0]) {
		t.Fatal("source fd still open")
	}
	if _, err := Take(conn); err == nil {
		t.Fatal("second Take closed the source again")
	}
	if conn.closes != 2 {
		t.Fatalf("second take closes %d, want the counter to record the refused close", conn.closes)
	}
}

func TestTakeClosesDupingConnOnce(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	peer := os.NewFile(uintptr(fds[1]), "peer")
	t.Cleanup(func() { _ = peer.Close() })
	conn := &countingConn{orig: fds[0], file: func() (*os.File, error) {
		nfd, err := unix.Dup(fds[0])
		if err != nil {
			return nil, err
		}
		f := os.NewFile(uintptr(nfd), "dup")
		if f == nil {
			_ = unix.Close(nfd)
			return nil, fmt.Errorf("dup")
		}
		return f, nil
	}}
	before := countFDs(t)
	got, err := Take(conn)
	if err != nil {
		t.Fatal(err)
	}
	if conn.closes != 1 {
		t.Fatalf("closes %d", conn.closes)
	}
	if _, err := unix.Write(int(got.Fd()), []byte("y")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := peer.Read(buf); err != nil || buf[0] != 'y' {
		t.Fatalf("peer %v %q", err, buf)
	}
	if err := got.Close(); err != nil {
		t.Fatal(err)
	}
	if err := got.Close(); err == nil {
		t.Fatal("returned file closed twice")
	}
	after := countFDs(t)
	if after != before-1 {
		t.Fatalf("fds before %d after %d, want the source closed and no leaked dup", before, after)
	}
}

func TestTakeNetConn(t *testing.T) {
	a, b := netConnPair(t)
	wrap := &closeCount{Conn: a}
	got, err := Take(wrap)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = got.Close() })
	if wrap.closes != 1 {
		t.Fatalf("closes %d", wrap.closes)
	}
	if _, err := got.Write([]byte("z")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := b.Read(buf); err != nil || buf[0] != 'z' {
		t.Fatalf("peer %v %q", err, buf)
	}
}

type closeCount struct {
	net.Conn
	closes int
}

func (c *closeCount) Close() error {
	c.closes++
	return c.Conn.Close()
}

func (c *closeCount) File() (*os.File, error) {
	type filer interface{ File() (*os.File, error) }
	return c.Conn.(filer).File()
}

func netConnPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, err := net.FileConn(os.NewFile(uintptr(fds[0]), "a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := net.FileConn(os.NewFile(uintptr(fds[1]), "b"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return a, b
}

func countFDs(t *testing.T) int {
	t.Helper()
	// Readdirnames, not ReadDir. On Darwin, ReadDir fstatat's each
	// /dev/fd entry and that stat fails with EBADF.
	path := "/proc/self/fd"
	if runtime.GOOS == "darwin" {
		path = "/dev/fd"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	return len(names)
}
