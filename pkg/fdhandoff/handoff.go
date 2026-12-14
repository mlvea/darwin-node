// Package fdhandoff moves a connection's descriptor into an *os.File
// that this process owns. File() on a net.Conn usually dups, but a
// connection that returns the same descriptor must not be closed twice:
// the second close hits a reused fd.
package fdhandoff

import (
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// FileConn is the subset of a connection that can hand off its descriptor.
type FileConn interface {
	File() (*os.File, error)
	Close() error
}

// Pair is a FileConn built from two functions. Virtio handoff uses it
// so the owner's close, not the inner net.Conn's close, runs once.
type Pair struct {
	Open func() (*os.File, error)
	Shut func() error
}

func (p Pair) File() (*os.File, error) {
	if p.Open == nil {
		return nil, fmt.Errorf("fdhandoff: nil file")
	}
	return p.Open()
}

func (p Pair) Close() error {
	if p.Shut == nil {
		return nil
	}
	return p.Shut()
}

// Take dups the descriptor File returns, closes src exactly once, and
// returns the dup. The *os.File from File is closed when it is a
// separate descriptor. When it is the same descriptor Close already
// released, its finalizer is disarmed so a later GC cannot close a
// reused fd.
func Take(src FileConn) (*os.File, error) {
	if src == nil {
		return nil, fmt.Errorf("fdhandoff: nil connection")
	}
	f, err := src.File()
	if err != nil {
		_ = src.Close()
		return nil, err
	}
	if f == nil {
		_ = src.Close()
		return nil, fmt.Errorf("fdhandoff: connection has no file descriptor")
	}
	dup, err := dupRaw(f)
	if err != nil {
		releaseFile(f)
		_ = src.Close()
		return nil, err
	}
	closeErr := src.Close()
	releaseFile(f)
	if closeErr != nil {
		_ = unix.Close(dup)
		return nil, closeErr
	}
	unix.CloseOnExec(dup)
	out := os.NewFile(uintptr(dup), "vsock")
	if out == nil {
		_ = unix.Close(dup)
		return nil, fmt.Errorf("fdhandoff: dup file")
	}
	return out, nil
}

func dupRaw(f *os.File) (int, error) {
	sc, err := f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var nfd int
	var derr error
	if err := sc.Control(func(fd uintptr) {
		nfd, derr = unix.Dup(int(fd))
	}); err != nil {
		return 0, err
	}
	if derr != nil {
		return 0, derr
	}
	return nfd, nil
}

// releaseFile closes f when its descriptor is still open. File() dups
// in that case, and Close did not release this copy. When the descriptor
// is already closed, f and the source shared it: disarm the finalizer
// instead of closing a number that may have been reused.
//
// The probe is racy if the descriptor is closed and reused before
// F_GETFD. Production net.Conn.File dups, so the descriptor stays open
// and the race does not apply. Tests are single-threaded.
func releaseFile(f *os.File) {
	if f == nil {
		return
	}
	fd := f.Fd()
	if fd == ^uintptr(0) || !fdOpen(int(fd)) {
		runtime.SetFinalizer(f, nil)
		return
	}
	_ = f.Close()
}

func fdOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil
}
