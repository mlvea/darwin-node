//go:build darwin

package hwgate

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type bpfDev struct {
	fd      int
	buf     []byte
	pending [][]byte
}

// OpenGuestNIC opens a BPF device on iface so the guest probe can send
// Ethernet frames with its own source MAC. An empty name is rejected
// before a device node is opened.
func OpenGuestNIC(iface string) (FrameDevice, error) {
	if iface == "" {
		return nil, errors.New("guest nic interface is empty")
	}
	if len(iface) >= unix.IFNAMSIZ {
		return nil, fmt.Errorf("interface name %q too long", iface)
	}
	if unix.BPF_ALIGNMENT != 4 || unix.SizeofBpfHdr != 20 {
		return nil, errors.New("unexpected Darwin bpf header layout")
	}
	fd, err := openBPF()
	if err != nil {
		return nil, err
	}
	if err := configureBPF(fd, iface); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	blen, err := ioctlUint32(fd, unix.BIOCGBLEN, 0)
	if err != nil || blen < 20+1518 || blen > 4<<20 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("bpf buffer length %d: %w", blen, err)
	}
	return &bpfDev{fd: fd, buf: make([]byte, blen)}, nil
}

func openBPF() (int, error) {
	var last error
	for i := 0; i < 256; i++ {
		fd, err := unix.Open(fmt.Sprintf("/dev/bpf%d", i), unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err == nil {
			return fd, nil
		}
		last = err
		if err == unix.ENOENT {
			break
		}
	}
	if last == nil {
		last = errors.New("no bpf device")
	}
	return -1, fmt.Errorf("open bpf: %w", last)
}

func configureBPF(fd int, iface string) error {
	if _, err := ioctlUint32(fd, unix.BIOCSBLEN, 256*1024); err != nil {
		return fmt.Errorf("BIOCSBLEN: %w", err)
	}
	if _, err := ioctlUint32(fd, unix.BIOCSDLT, uint32(unix.DLT_EN10MB)); err != nil {
		return fmt.Errorf("BIOCSDLT: %w", err)
	}
	if err := ioctlIfName(fd, unix.BIOCSETIF, iface); err != nil {
		return fmt.Errorf("BIOCSETIF %s: %w", iface, err)
	}
	if _, err := ioctlUint32(fd, unix.BIOCSHDRCMPLT, 1); err != nil {
		return fmt.Errorf("BIOCSHDRCMPLT: %w", err)
	}
	if _, err := ioctlUint32(fd, unix.BIOCIMMEDIATE, 1); err != nil {
		return fmt.Errorf("BIOCIMMEDIATE: %w", err)
	}
	// Promiscuous mode lets us see a reply addressed to the spoofed MAC.
	// Failure is not fatal; the cross-slot cache check still stands.
	// BIOCPROMISC is _IO and takes no argument.
	_ = bpfIoctl(fd, unix.BIOCPROMISC, nil)
	return nil
}

func (d *bpfDev) Send(frame []byte) error {
	if len(frame) == 0 {
		return errors.New("empty frame")
	}
	_, err := unix.Write(d.fd, frame)
	return err
}

func (d *bpfDev) Recv(timeout time.Duration) ([]byte, error) {
	if len(d.pending) > 0 {
		f := d.pending[0]
		d.pending = d.pending[1:]
		return f, nil
	}
	n, err := pollRead(d.fd, timeout, d.buf)
	if err != nil {
		return nil, err
	}
	frames := ParseBPFBatch(d.buf[:n])
	if len(frames) == 0 {
		return nil, errors.New("bpf read had no frame")
	}
	d.pending = frames[1:]
	return frames[0], nil
}

func (d *bpfDev) Close() error {
	if d.fd < 0 {
		return nil
	}
	err := unix.Close(d.fd)
	d.fd = -1
	return err
}

func ioctlUint32(fd int, req uint, v uint32) (uint32, error) {
	if err := bpfIoctl(fd, req, unsafe.Pointer(&v)); err != nil {
		return v, err
	}
	return v, nil
}

func ioctlIfName(fd int, req uint, name string) error {
	// Darwin BIOCSETIF encodes a 32-byte ifreq (IFNAMSIZ plus sockaddr).
	var buf [32]byte
	copy(buf[:], name)
	return bpfIoctl(fd, req, unsafe.Pointer(&buf[0]))
}

// bpfIoctl issues a BPF ioctl. x/sys exports libSystem wrappers for a
// few requests only, and none of them cover BPF. SYS_IOCTL is the
// direct-syscall path those wrappers replaced for everything else.
func bpfIoctl(fd int, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg)) //nolint:staticcheck // no exported BPF ioctl wrapper
	if errno != 0 {
		return errno
	}
	return nil
}
