package config

import (
	"errors"
	"fmt"
	"sync"
)

// CheckStartup is the process-start check for --vm-network and --vm-net-mtu.
//
// Userspace is the default. It is parsed inside the per-VM supervisor, so
// the agent role can select it only when supervisors are on. There is no
// silent fallback to NAT: a missing supervisor is an error that names both
// flags. The supervisor role accepts userspace on its own, with
// --vm-supervisor left off. NAT has no supervisor requirement and is
// deprecated; the caller logs NATDeprecationMessage.
//
// Userspace also refuses to start when an Ethernet frame (MTU plus the
// Ethernet header) does not fit the host unix-datagram limits
// net.local.dgram.maxdgram and net.local.dgram.recvspace. macOS defaults
// are 2048 and 4096, which return EMSGSIZE for jumbo frames. Hosts that
// do not have those sysctls (Linux tests) skip that comparison.
//
// --network-mode (nat, bridged, disabled) is a different switch. The
// userspace path attaches a file-handle NIC and does not consult it, so
// this check does not reject a combination of the two. A fake runtime
// inside the supervisor is how tests drive the control socket; the
// supervisor process accepts --vm-network=userspace in that case too.
func CheckStartup(v *VMNetwork, sup Supervisor) error {
	if v == nil {
		return fmt.Errorf("nil vm network")
	}
	v.Normalize()
	switch v.Mode {
	case VMNetworkNAT, VMNetworkUserspace:
	default:
		return fmt.Errorf("vm network must be nat or userspace, got %q", v.Mode)
	}
	if err := validateNetMTU(v.MTU); err != nil {
		return err
	}
	if v.Userspace() && sup.Role != RoleSupervisor && !sup.Enabled() {
		return fmt.Errorf("--vm-network=userspace requires --vm-supervisor=on and a run directory (--vm-supervisor-run-dir when the default is empty). userspace is the default guest NIC. Pass --vm-supervisor=on, or pass --vm-network=nat to keep the deprecated VZNATNetworkDeviceAttachment")
	}
	if v.Userspace() {
		if err := checkDatagramMTU(v.MTU); err != nil {
			return err
		}
	}
	return nil
}

func validateNetMTU(mtu int) error {
	if mtu < MinNetMTU || mtu > MaxNetMTU {
		return fmt.Errorf("--vm-net-mtu %d is outside %d-%d", mtu, MinNetMTU, MaxNetMTU)
	}
	return nil
}

var (
	dgramMu         sync.Mutex
	readDgramLimits = readHostDgramLimits
)

func checkDatagramMTU(mtu int) error {
	dgramMu.Lock()
	read := readDgramLimits
	dgramMu.Unlock()
	maxdgram, recvspace, err := read()
	if err != nil {
		if errors.Is(err, errDgramUnsupported) {
			return nil
		}
		return fmt.Errorf("read net.local.dgram.maxdgram and net.local.dgram.recvspace: %w", err)
	}
	frame := mtu + EthernetHeaderBytes
	if frame <= maxdgram && frame <= recvspace {
		return nil
	}
	return fmt.Errorf("refusing --vm-net-mtu=%d: ethernet frames are %d bytes (MTU+%d header) but net.local.dgram.maxdgram=%d and net.local.dgram.recvspace=%d; macOS defaults are 2048 and 4096 and a larger frame returns EMSGSIZE. Raise both limits to at least %d, for example: sudo sysctl -w net.local.dgram.maxdgram=%d net.local.dgram.recvspace=%d",
		mtu, frame, EthernetHeaderBytes, maxdgram, recvspace, frame, frame, frame)
}
