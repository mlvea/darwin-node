//go:build darwin && arm64

package vz

import (
	"context"
	"fmt"
	"net"
	"os"
	"reflect"
	"unsafe"

	"github.com/Code-Hex/vz/v3"
	"github.com/mlvea/darwin-node/pkg/fdhandoff"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/types"
	"golang.org/x/sys/unix"
)

func newFileHandleAttachment(snd, rcv, mtu int) (*nicFiles, vz.NetworkDeviceAttachment, error) {
	nic, err := newNICSocketpair(snd, rcv)
	if err != nil {
		return nil, nil, err
	}
	att, err := vz.NewFileHandleNetworkDeviceAttachment(nic.vm)
	if err != nil {
		nic.Close()
		return nil, nil, err
	}
	if mtu > 0 {
		if err := att.SetMaximumTransmissionUnit(mtu); err != nil {
			nic.Close()
			return nil, nil, fmt.Errorf("file-handle mtu %d: %w", mtu, err)
		}
	}
	return nic, att, nil
}

// OpenChannels dups the host NIC and dials the guest agent port. The
// guest-agent bytes are not read here.
func (m *machine) OpenChannels(ctx context.Context) (*os.File, *os.File, error) {
	if m.nic == nil || m.nic.host == nil {
		return nil, nil, fmt.Errorf("file-handle network is not attached")
	}
	netFD, err := dupOSFile(m.nic.host)
	if err != nil {
		return nil, nil, err
	}
	agentFD, err := m.dialGuestAgent(ctx)
	if err != nil {
		_ = netFD.Close()
		return nil, nil, err
	}
	return netFD, agentFD, nil
}

// CloseChannels releases nothing. OpenChannels returns caller-owned dups,
// and the NIC pair stays open until Stop. A vsock dial still in Connect
// ends when the context passed to OpenChannels is cancelled.
func (m *machine) CloseChannels() error { return nil }

// PauseAndSave pauses the VM and writes its state. SaveMachineStateToPath
// is a macOS 14 API. On macOS 13 the framework returns an error and the
// floor of this process stays macOS 13.
func (m *machine) PauseAndSave(_ context.Context, path string) error {
	if m.vm == nil {
		return fmt.Errorf("vm is not running")
	}
	if err := m.vm.Pause(); err != nil {
		return err
	}
	return m.vm.SaveMachineStateToPath(path)
}

func (m *machine) dialGuestAgent(ctx context.Context) (*os.File, error) {
	devs := m.vm.SocketDevices()
	if len(devs) == 0 {
		return nil, fmt.Errorf("vm has no virtio socket")
	}
	type result struct {
		conn *vz.VirtioSocketConnection
		err  error
	}
	ch := make(chan result, 1)
	// Connect submits on the virtualization queue and does not take a
	// context. If the guest is not listening, v3 may never complete the
	// call. The goroutine below closes a late connection after cancel.
	// That wait is hardware-pending: a guest that never listens leaks
	// the goroutine until the process exits.
	go func() {
		c, err := devs[0].Connect(uint32(types.GuestVsockPort))
		ch <- result{c, err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			r := <-ch
			if r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			if r.conn != nil {
				_ = r.conn.Close()
			}
			return nil, r.err
		}
		return fileFromVirtio(r.conn)
	}
}

// fileFromVirtio dups the unix socket hidden in VirtioSocketConnection.
// v3 does not export it. rawConn is a net.Conn produced by net.FileConn,
// so File dups the descriptor. The virtio conn is closed so only the dup
// remains.
func fileFromVirtio(conn *vz.VirtioSocketConnection) (*os.File, error) {
	if conn == nil {
		return nil, fmt.Errorf("nil vsock connection")
	}
	field := reflect.ValueOf(conn).Elem().FieldByName("rawConn")
	if !field.IsValid() || !field.CanAddr() {
		return nil, fmt.Errorf("virtio socket connection has no rawConn")
	}
	exposed := reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
	nc, _ := exposed.Interface().(net.Conn)
	if nc == nil {
		return nil, fmt.Errorf("virtio socket connection has no file")
	}
	withFile, ok := nc.(interface{ File() (*os.File, error) })
	if !ok {
		return nil, fmt.Errorf("virtio socket connection cannot expose a file")
	}
	// Close the virtio owner once. Take dups the descriptor File()
	// returns and closes that intermediate file when it is a separate
	// dup, so a File() that does not dup cannot be closed twice.
	return fdhandoff.Take(fdhandoff.Pair{
		Open: withFile.File,
		Shut: conn.Close,
	})
}

func dupOSFile(f *os.File) (*os.File, error) {
	sc, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var nfd int
	var derr error
	if err := sc.Control(func(fd uintptr) {
		nfd, derr = unix.Dup(int(fd))
	}); err != nil {
		return nil, err
	}
	if derr != nil {
		return nil, derr
	}
	unix.CloseOnExec(nfd)
	if err := unix.SetNonblock(nfd, true); err != nil {
		_ = unix.Close(nfd)
		return nil, err
	}
	out := os.NewFile(uintptr(nfd), f.Name())
	if out == nil {
		_ = unix.Close(nfd)
		return nil, fmt.Errorf("dup file")
	}
	return out, nil
}

var (
	_ runtime.PauseSaver    = (*machine)(nil)
	_ runtime.ChannelSource = (*machine)(nil)
	_ runtime.ChannelCloser = (*machine)(nil)
)
