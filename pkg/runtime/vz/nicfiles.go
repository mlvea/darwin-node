package vz

import (
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// nicFiles is the datagram socketpair for a file-handle NIC.
// vm is the end the virtual machine reads. host is the end the
// supervisor gateway reads. Both *os.File values stay reachable until
// Close: a collected *os.File finalizer closes the descriptor, and
// Virtualization.framework may not dup the descriptor it is given.
type nicFiles struct {
	once sync.Once
	vm   *os.File
	host *os.File
}

func (n *nicFiles) Close() {
	if n == nil {
		return
	}
	n.once.Do(func() {
		if n.vm != nil {
			_ = n.vm.Close()
		}
		if n.host != nil {
			_ = n.host.Close()
		}
	})
}

// newNICSocketpair returns a connected SOCK_DGRAM pair. snd and rcv are
// applied to both ends. The host end is non-blocking so the agent can
// poll it. The VM end stays blocking: Virtualization.framework calls Fd,
// which would detach a poller.
func newNICSocketpair(snd, rcv int) (*nicFiles, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	for _, fd := range fds {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, snd); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, err
		}
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, rcv); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, err
		}
	}
	if err := unix.SetNonblock(fds[1], true); err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		return nil, err
	}
	vmFile := os.NewFile(uintptr(fds[0]), "vz-nic-vm")
	hostFile := os.NewFile(uintptr(fds[1]), "vz-nic-host")
	if vmFile == nil || hostFile == nil {
		if vmFile != nil {
			_ = vmFile.Close()
		} else {
			_ = unix.Close(fds[0])
		}
		if hostFile != nil {
			_ = hostFile.Close()
		} else {
			_ = unix.Close(fds[1])
		}
		return nil, fmt.Errorf("file-handle socket")
	}
	return &nicFiles{vm: vmFile, host: hostFile}, nil
}
