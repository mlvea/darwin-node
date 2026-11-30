//go:build linux

package hwgate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/sys/unix"
)

type packetDev struct {
	fd int
}

// OpenGuestNIC binds an AF_PACKET socket to iface. Sending requires
// CAP_NET_RAW. An empty name is rejected before a socket is opened.
func OpenGuestNIC(iface string) (FrameDevice, error) {
	if iface == "" {
		return nil, errors.New("guest nic interface is empty")
	}
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_ALL)))
	if err != nil {
		return nil, fmt.Errorf("af_packet: %w", err)
	}
	sa := &unix.SockaddrLinklayer{
		Protocol: htons(unix.ETH_P_ALL),
		Ifindex:  ifi.Index,
	}
	if err := unix.Bind(fd, sa); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("bind %s: %w", iface, err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &packetDev{fd: fd}, nil
}

func (d *packetDev) Send(frame []byte) error {
	if len(frame) == 0 {
		return errors.New("empty frame")
	}
	_, err := unix.Write(d.fd, frame)
	return err
}

func (d *packetDev) Recv(timeout time.Duration) ([]byte, error) {
	buf := make([]byte, 65536)
	n, err := pollRead(d.fd, timeout, buf)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errors.New("empty frame")
	}
	return append([]byte(nil), buf[:n]...), nil
}

func (d *packetDev) Close() error {
	if d.fd < 0 {
		return nil
	}
	err := unix.Close(d.fd)
	d.fd = -1
	return err
}

func htons(v uint16) uint16 {
	b := make([]byte, 2)
	binary.BigEndian.PutUint16(b, v)
	return binary.NativeEndian.Uint16(b)
}
