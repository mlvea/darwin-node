//go:build unix

package hwgate

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

type dgramDev struct {
	fd int
}

// NewSocketpair is a connected datagram pair used as a fake guest NIC.
func NewSocketpair() (*dgramDev, *dgramDev, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil, nil, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	for _, fd := range fds {
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 4<<20)
		_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 4<<20)
		if err := unix.SetNonblock(fd, true); err != nil {
			_ = unix.Close(fds[0])
			_ = unix.Close(fds[1])
			return nil, nil, err
		}
	}
	return &dgramDev{fd: fds[0]}, &dgramDev{fd: fds[1]}, nil
}

func (d *dgramDev) Send(frame []byte) error {
	if d == nil || d.fd < 0 {
		return errors.New("nic closed")
	}
	if len(frame) == 0 {
		return errors.New("empty frame")
	}
	_, err := unix.Write(d.fd, frame)
	return err
}

func (d *dgramDev) Recv(timeout time.Duration) ([]byte, error) {
	if d == nil || d.fd < 0 {
		return nil, errors.New("nic closed")
	}
	buf := make([]byte, 65536)
	n, err := pollRead(d.fd, timeout, buf)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, os.ErrDeadlineExceeded
	}
	return append([]byte(nil), buf[:n]...), nil
}

func (d *dgramDev) Close() error {
	if d == nil || d.fd < 0 {
		return nil
	}
	err := unix.Close(d.fd)
	d.fd = -1
	return err
}

func pollRead(fd int, timeout time.Duration, buf []byte) (int, error) {
	if timeout <= 0 {
		timeout = time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return 0, os.ErrDeadlineExceeded
		}
		ms := int(remain.Milliseconds())
		if ms < 1 {
			ms = 1
		}
		pf := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(pf, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, os.ErrDeadlineExceeded
		}
		nr, err := unix.Read(fd, buf)
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			continue
		}
		return nr, err
	}
}
