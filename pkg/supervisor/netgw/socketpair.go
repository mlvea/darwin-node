package netgw

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// Socketpair returns a connected SOCK_DGRAM pair sized for the default
// MTU. host is the supervisor end. guest is the VM end.
func Socketpair() (host, guest *os.File, err error) {
	return SocketpairMTU(MTU)
}

// SocketpairMTU is Socketpair with buffers sized for mtu.
func SocketpairMTU(mtu int) (host, guest *os.File, err error) {
	snd, rcv := BufferSizes(mtu)
	// SOCK_CLOEXEC is not in the Darwin x/sys used here. CloseOnExec
	// below covers both platforms.
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("netgw socketpair: %w", err)
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	for _, fd := range fds {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, snd); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, nil, fmt.Errorf("netgw SO_SNDBUF: %w", err)
		}
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, rcv); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, nil, fmt.Errorf("netgw SO_RCVBUF: %w", err)
		}
	}
	host = os.NewFile(uintptr(fds[0]), "netgw-host")
	guest = os.NewFile(uintptr(fds[1]), "netgw-guest")
	if host == nil || guest == nil {
		if host != nil {
			_ = host.Close()
		} else {
			_ = unix.Close(fds[0])
		}
		if guest != nil {
			_ = guest.Close()
		} else {
			_ = unix.Close(fds[1])
		}
		return nil, nil, fmt.Errorf("netgw socketpair: bad fd")
	}
	return host, guest, nil
}

func fileConn(f *os.File) (net.Conn, error) {
	dup, err := dupFile(f)
	if err != nil {
		return nil, err
	}
	c, err := net.FileConn(dup)
	_ = dup.Close()
	if err != nil {
		return nil, err
	}
	return c, nil
}

func dupFile(f *os.File) (*os.File, error) {
	if f == nil {
		return nil, fmt.Errorf("netgw: nil file")
	}
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var nfd int
	var derr error
	if err := raw.Control(func(fd uintptr) {
		nfd, derr = unix.Dup(int(fd))
	}); err != nil {
		return nil, err
	}
	if derr != nil {
		return nil, derr
	}
	unix.CloseOnExec(nfd)
	out := os.NewFile(uintptr(nfd), f.Name())
	if out == nil {
		_ = unix.Close(nfd)
		return nil, fmt.Errorf("netgw: dup")
	}
	return out, nil
}
