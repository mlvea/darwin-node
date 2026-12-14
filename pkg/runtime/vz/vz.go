//go:build darwin && arm64

// Package vz wraps Virtualization.framework via Code-Hex/vz.
// Device attach order (bootloader, graphics, NAT/bridged, virtio-fs,
// keyboard/pointing, virtio entropy) is derived from Agoda
// macOS-vz-kubelet pkg/vm/config (Apache-2.0) and the Code-Hex/vz macOS
// examples (MIT).
package vz

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/Code-Hex/vz/v3"
	"github.com/mlvea/darwin-node/internal/netutil"
	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/supervisor/netgw"
	"github.com/mlvea/darwin-node/pkg/types"
	"github.com/mlvea/darwin-node/pkg/vmidentity"
)

// Runtime is the production Virtualization.framework backend.
type Runtime struct {
	Opts      runtime.Options
	trace     *Trace
	traceErr  error
	userspace bool
}

func New(opts runtime.Options) *Runtime {
	r := &Runtime{Opts: opts}
	r.initTrace()
	return r
}

func (r *Runtime) Name() types.RuntimeName { return types.RuntimeVZ }

func (r *Runtime) Create(ctx context.Context, spec types.VMSpec) (_ runtime.Machine, err error) {
	if r.traceErr != nil {
		return nil, fmt.Errorf("vz trace: %w", r.traceErr)
	}
	r.bindTraceSecrets(spec.AgentToken)
	if err = Available(); err != nil {
		return nil, err
	}
	if spec.CPU == 0 {
		spec.CPU = 2
	}
	if spec.MemoryBytes == 0 {
		spec.MemoryBytes = 4 << 30
	}
	if spec.CPU, err = clampCPU(spec.CPU); err != nil {
		return nil, err
	}
	if spec.MemoryBytes, err = clampMemory(spec.MemoryBytes); err != nil {
		return nil, err
	}
	var boot vmidentity.Boot
	var ident *vz.MacMachineIdentifier
	spec, boot, ident, err = preparePlatform(spec)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = boot.Release()
		}
	}()
	cfg, nic, err := buildConfig(spec, r.Opts, boot, ident, r.userspace)
	if err != nil {
		return nil, err
	}
	defer func() {
		if nic != nil {
			nic.Close()
		}
	}()
	var cons *serialConsole
	var logPump *serialPump
	defer func() {
		if err != nil {
			if logPump != nil {
				_ = logPump.Close()
			}
			if cons != nil {
				_ = cons.Close()
			}
		}
	}()
	var ports []*vz.VirtioConsoleDeviceSerialPortConfiguration
	logPump, ports, err = attachPodSerialLog(podDirectory(spec.DiskPath))
	if err != nil {
		return nil, fmt.Errorf("serial log: %w", err)
	}
	if r.Opts.SerialConsole {
		var port *vz.VirtioConsoleDeviceSerialPortConfiguration
		cons, port, err = interactiveSerialPort()
		if err != nil {
			return nil, fmt.Errorf("serial console: %w", err)
		}
		ports = append(ports, port)
	}
	cfg.SetSerialPortsVirtualMachineConfiguration(ports)
	ok, err := cfg.Validate()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("invalid virtual machine configuration")
	}
	vm, err := vz.NewVirtualMachine(cfg)
	if err != nil {
		return nil, err
	}
	// The platform config retains the Objective-C identifier. Keep the
	// Go wrapper alive until that copy has happened.
	goruntime.KeepAlive(ident)
	m := &machine{id: spec.ID, spec: spec, vm: vm, token: spec.AgentToken, console: cons, serialLog: logPump, nic: nic, boot: boot, trace: r.trace, userspace: r.userspace, netMTU: r.Opts.NetMTU}
	nic = nil
	return m, nil
}

// serialConsole is a raw byte stream to the VM's serial port. Read returns
// guest output; Write sends bytes into the guest console.
type serialConsole struct {
	r *os.File // guest → host
	w *os.File // host → guest
}

func (s *serialConsole) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *serialConsole) Write(p []byte) (int, error) { return s.w.Write(p) }

func (s *serialConsole) Close() error {
	errR := s.r.Close()
	errW := s.w.Close()
	if errR != nil {
		return errR
	}
	return errW
}

func interactiveSerialPort() (*serialConsole, *vz.VirtioConsoleDeviceSerialPortConfiguration, error) {
	hostToGuestR, hostToGuestW, err := os.Pipe() // VZ reads R; we write W
	if err != nil {
		return nil, nil, err
	}
	guestToHostR, guestToHostW, err := os.Pipe() // VZ writes W; we read R
	if err != nil {
		_ = hostToGuestR.Close()
		_ = hostToGuestW.Close()
		return nil, nil, err
	}
	att, err := vz.NewFileHandleSerialPortAttachment(hostToGuestR, guestToHostW)
	if err != nil {
		_ = hostToGuestR.Close()
		_ = hostToGuestW.Close()
		_ = guestToHostR.Close()
		_ = guestToHostW.Close()
		return nil, nil, err
	}
	port, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(att)
	if err != nil {
		_ = hostToGuestR.Close()
		_ = hostToGuestW.Close()
		_ = guestToHostR.Close()
		_ = guestToHostW.Close()
		return nil, nil, err
	}
	return &serialConsole{r: guestToHostR, w: hostToGuestW}, port, nil
}

type machine struct {
	id    types.MachineID
	spec  types.VMSpec
	vm    *vz.VirtualMachine
	token string

	started   *time.Time
	finished  *time.Time
	ip        string
	listener  net.Listener
	disp      *agentDispatch
	console   *serialConsole
	serialLog *serialPump
	nic       *nicFiles
	boot      vmidentity.Boot
	trace     *Trace
	userspace bool
	netMTU    int
	gwClose   func() error
}

func (m *machine) ID() types.MachineID { return m.id }

func (m *machine) Start(ctx context.Context) error {
	_ = ctx
	var ln net.Listener
	if devs := m.vm.SocketDevices(); len(devs) > 0 {
		if l, err := devs[0].Listen(uint32(types.GuestVsockPort)); err == nil {
			ln = l
		}
	}
	// Accept starts before the guest can dial. Connections that arrive
	// with nobody waiting are closed instead of sitting in the vz buffer.
	m.armVsock(ln)
	if m.userspace {
		if err := m.startUserspace(); err != nil {
			if m.disp != nil {
				_ = m.disp.Close()
				m.disp = nil
			}
			m.listener = nil
			return err
		}
	}
	// A nil *serialConsole passed as an io.Closer is not a nil interface.
	var console io.Closer
	if m.console != nil {
		console = m.console
	}
	started, err := finishStart(m.observe("start", func() error { return m.vm.Start() }), m.listener, console, time.Now())
	if err != nil {
		// Stop must not close these again. The VM did not come up, or
		// Start failed after the listener was already open.
		if m.disp != nil {
			_ = m.disp.Close()
			m.disp = nil
		}
		m.listener = nil
		m.console = nil
		if m.serialLog != nil {
			_ = m.serialLog.Close()
			m.serialLog = nil
		}
		m.stopUserspace()
		return err
	}
	m.started = started
	return nil
}

// armVsock replaces the accept loop. The previous listener is closed with
// the previous loop so a restart cannot leave two of them running.
func (m *machine) armVsock(ln net.Listener) {
	if m.disp != nil {
		_ = m.disp.Close()
		m.disp = nil
	}
	m.listener = ln
	if ln != nil {
		m.disp = startAgentDispatch(ln)
	}
}

func (m *machine) Stop(ctx context.Context, graceful time.Duration) error {
	// RequestStop asks the guest to shut down. The old wait slept the
	// whole grace period even after the VM had already stopped, so every
	// pod delete took at least terminationGracePeriodSeconds and a hard
	// Stop afterwards could add another wait.
	if graceful > 0 && m.vm.State() != vz.VirtualMachineStateStopped {
		_ = m.observe("request_stop", func() error {
			_, reqErr := m.vm.RequestStop()
			return reqErr
		})
	}
	stopped := waitUntilStopped(ctx, graceful, systemGraceClock{}, func() vmState {
		return mapVZState(m.vm.State())
	})
	var stopErr error
	if !stopped {
		stopErr = m.observe("stop", func() error { return m.vm.Stop() })
	}
	// Drop the accept loop before finishStop closes the listener again.
	// Close is idempotent; a conn nobody is waiting for is already closed.
	if m.disp != nil {
		_ = m.disp.Close()
		m.disp = nil
	}
	// A nil *serialConsole passed as an io.Closer is not a nil interface
	// and Close would panic. Pass a nil interface instead.
	var console io.Closer
	if m.console != nil {
		console = m.console
	}
	// Close the listener and console even when Stop fails. finishStop
	// leaves finished unset on that path.
	finished, err := finishStop(stopErr, m.listener, console, time.Now())
	m.listener = nil
	m.console = nil
	if m.serialLog != nil {
		_ = m.serialLog.Close()
		m.serialLog = nil
	}
	m.stopUserspace()
	if m.nic != nil {
		m.nic.Close()
		m.nic = nil
	}
	if finished != nil {
		m.finished = finished
	}
	// Unlink the pod aux after the stop attempt. The golden image is not
	// this path. A second Stop is a no-op. The stop error stays the one
	// the caller can act on.
	if rerr := m.boot.Release(); rerr != nil && err == nil {
		return rerr
	}
	return err
}

func mapVZState(s vz.VirtualMachineState) vmState {
	switch s {
	case vz.VirtualMachineStateStopped:
		return vmStateStopped
	case vz.VirtualMachineStateStopping:
		return vmStateStopping
	default:
		return vmStateRunning
	}
}

func (m *machine) Status() types.VMStatus {
	st := types.VMStatus{IP: m.ip, MAC: m.spec.MAC, StartedAt: m.started, FinishedAt: m.finished, Transport: types.TransportVsock}
	if m.vm == nil {
		st.State = types.VMPending
		return st
	}
	switch m.vm.State() {
	case vz.VirtualMachineStateStarting:
		st.State = types.VMStarting
	case vz.VirtualMachineStateRunning:
		st.State = types.VMRunning
	case vz.VirtualMachineStateStopping:
		st.State = types.VMStopping
	case vz.VirtualMachineStateStopped:
		st.State = types.VMStopped
	default:
		st.State = types.VMFailed
	}
	return st
}

func (m *machine) DialAgent(ctx context.Context) (*guest.Client, error) {
	dialCtx, cancel := agentDialContext(ctx)
	defer cancel()
	m.ensureVsockListener()
	if m.disp == nil {
		m.trackAssignedIP()
		return nil, fmt.Errorf("guest agent unreachable over vsock")
	}
	vsockCtx, vcancel := vsockAttemptContext(dialCtx)
	conn, err := m.disp.Wait(vsockCtx)
	vcancel()
	if err != nil {
		// ARP is the host's record of the address it handed the VM. A miss
		// leaves the previous address in place. The guest's NetInfo is not
		// this record.
		m.trackAssignedIP()
		return nil, fmt.Errorf("guest agent unreachable over vsock: %w", err)
	}
	cli, derr := guest.Dial(dialCtx, conn, m.token, "darwin-node")
	if derr != nil {
		_ = conn.Close()
		m.trackAssignedIP()
		return nil, fmt.Errorf("guest agent handshake: %w", derr)
	}
	m.trackAssignedIP()
	return cli, nil
}

func (m *machine) ensureVsockListener() {
	if m.listener != nil || m.vm == nil {
		return
	}
	if devs := m.vm.SocketDevices(); len(devs) > 0 {
		if ln, err := devs[0].Listen(uint32(types.GuestVsockPort)); err == nil {
			m.armVsock(ln)
		}
	}
}

// trackAssignedIP records the ARP entry for this VM's MAC. An empty lookup
// leaves the previous address in place.
func (m *machine) trackAssignedIP() {
	if m.spec.MAC == "" {
		return
	}
	found, err := netutil.IPForMAC(m.spec.MAC)
	if err != nil {
		return
	}
	found = strings.TrimSpace(found)
	if found == "" {
		return
	}
	m.ip = found
}

func (m *machine) Logs() io.ReadCloser {
	r, w := io.Pipe()
	go func() {
		defer w.Close()
		_, _ = io.WriteString(w, "vz runtime: use guest agent for logs\n")
	}()
	return r
}

// Console returns the break-glass serial stream, independent of the in-guest
// agent. Nil unless the runtime was constructed with SerialConsole enabled.
func (m *machine) Console() (io.ReadWriteCloser, error) {
	if m.console == nil {
		return nil, fmt.Errorf("serial console not enabled (start darwin-node with --serial-console)")
	}
	return m.console, nil
}

func buildConfig(spec types.VMSpec, opts runtime.Options, cold vmidentity.Boot, ident *vz.MacMachineIdentifier, userspace bool) (*vz.VirtualMachineConfiguration, *nicFiles, error) {
	boot, err := vz.NewMacOSBootLoader()
	if err != nil {
		return nil, nil, err
	}
	cfg, err := vz.NewVirtualMachineConfiguration(boot, spec.CPU, spec.MemoryBytes)
	if err != nil {
		return nil, nil, err
	}

	if err := attachGraphics(cfg, spec.Graphics); err != nil {
		return nil, nil, err
	}
	nic, err := attachNetwork(cfg, spec, opts, userspace)
	if err != nil {
		return nil, nil, err
	}
	if err := attachSocket(cfg); err != nil {
		if nic != nil {
			nic.Close()
		}
		return nil, nil, err
	}
	if err := attachShares(cfg, spec.Shares); err != nil {
		if nic != nil {
			nic.Close()
		}
		return nil, nil, err
	}
	if err := attachPlatformAndDisk(cfg, spec, cold, ident); err != nil {
		if nic != nil {
			nic.Close()
		}
		return nil, nil, err
	}
	return cfg, nic, nil
}

func attachGraphics(cfg *vz.VirtualMachineConfiguration, g types.Graphics) error {
	if !g.Enabled {
		return nil
	}
	if g.Width == 0 {
		g = types.DefaultGraphics()
	}
	dev, err := vz.NewMacGraphicsDeviceConfiguration()
	if err != nil {
		return err
	}
	disp, err := vz.NewMacGraphicsDisplayConfiguration(int64(g.Width), int64(g.Height), int64(g.PPI))
	if err != nil {
		return err
	}
	dev.SetDisplays(disp)
	cfg.SetGraphicsDevicesVirtualMachineConfiguration([]vz.GraphicsDeviceConfiguration{dev})
	return nil
}

func attachNetwork(cfg *vz.VirtualMachineConfiguration, spec types.VMSpec, opts runtime.Options, userspace bool) (*nicFiles, error) {
	var attachment vz.NetworkDeviceAttachment
	var nic *nicFiles
	var err error
	if userspace || opts.FileHandleNetwork {
		snd, rcv := 256*1024, 1024*1024
		mtu := 0
		if userspace {
			mtu = opts.NetMTU
			if mtu <= 0 {
				mtu = netgw.MTU
			}
			// SO_RCVBUF is twice SO_SNDBUF. The framework drops frames
			// when the receive buffer is smaller than that.
			snd, rcv = netgw.BufferSizes(mtu)
		}
		nic, attachment, err = newFileHandleAttachment(snd, rcv, mtu)
	} else if spec.NetworkMode == types.NetworkBridged && spec.BridgeDevice != "" {
		var found vz.BridgedNetwork
		for _, b := range vz.NetworkInterfaces() {
			if b.Identifier() == spec.BridgeDevice {
				found = b
				break
			}
		}
		if found == nil {
			return nil, fmt.Errorf("bridge interface %s not found", spec.BridgeDevice)
		}
		attachment, err = vz.NewBridgedNetworkDeviceAttachment(found)
	} else {
		attachment, err = vz.NewNATNetworkDeviceAttachment()
	}
	if err != nil {
		if nic != nil {
			nic.Close()
		}
		return nil, err
	}
	netDev, err := vz.NewVirtioNetworkDeviceConfiguration(attachment)
	if err != nil {
		if nic != nil {
			nic.Close()
		}
		return nil, err
	}
	if spec.MAC != "" {
		hw, err := parseHardware(spec.MAC)
		if err == nil && hw != nil {
			mac, mErr := vz.NewMACAddress(hw)
			if mErr == nil {
				netDev.SetMACAddress(mac)
			}
		}
	}
	cfg.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{netDev})
	return nic, nil
}

func attachSocket(cfg *vz.VirtualMachineConfiguration) error {
	sock, err := vz.NewVirtioSocketDeviceConfiguration()
	if err != nil {
		return err
	}
	cfg.SetSocketDevicesVirtualMachineConfiguration([]vz.SocketDeviceConfiguration{sock})
	return nil
}

func attachShares(cfg *vz.VirtualMachineConfiguration, shares []types.Share) error {
	if len(shares) == 0 {
		return nil
	}
	tag, err := vz.MacOSGuestAutomountTag()
	if err != nil {
		return err
	}
	dirs := make(map[string]*vz.SharedDirectory, len(shares))
	for _, s := range shares {
		d, err := vz.NewSharedDirectory(s.HostPath, s.ReadOnly)
		if err != nil {
			return err
		}
		dirs[s.Name] = d
	}
	share, err := vz.NewMultipleDirectoryShare(dirs)
	if err != nil {
		return err
	}
	fs, err := vz.NewVirtioFileSystemDeviceConfiguration(tag)
	if err != nil {
		return err
	}
	fs.SetDirectoryShare(share)
	cfg.SetDirectorySharingDevicesVirtualMachineConfiguration([]vz.DirectorySharingDeviceConfiguration{fs})
	return nil
}
