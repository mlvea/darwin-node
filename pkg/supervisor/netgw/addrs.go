package netgw

import "net"

const (
	// SocketBuf is the minimum SO_SNDBUF for a userspace socketpair.
	// The kernel may clamp it. Four mebibytes is the floor from the
	// Q16 design; BufferSizes raises it when 64 frames need more.
	SocketBuf = 4 << 20

	// EthernetHeaderBytes is the header in front of an MTU-sized
	// payload on the socketpair. VLAN tags are not included.
	EthernetHeaderBytes = 14

	// MTU is the Ethernet payload limit presented to the guest.
	MTU = 1500

	// PrefixLen is the synthetic subnet prefix. The guest and the gateway
	// are the only two addresses that matter; the prefix exists so the
	// stack has an on-link route back to the guest.
	PrefixLen = 24

	// DefaultMaxEntries is the per-slot conntrack cap. One slot cannot
	// open more host sockets than this, so a SYN flood stays inside the
	// supervisor process that owns the slot.
	DefaultMaxEntries = 4096

	etherTypeIPv4 = 0x0800
	etherTypeARP  = 0x0806
	etherTypeVLAN = 0x8100
	etherTypeIPv6 = 0x86DD

	protoTCP = 6
	protoUDP = 17

	dhcpServerPort = 67
	dhcpClientPort = 68
	dnsPort        = 53

	tcpFIN = 0x01
	tcpSYN = 0x02
	tcpRST = 0x04
	tcpPSH = 0x08
	tcpACK = 0x10

	// tcpBufMin, tcpBufDef, and tcpBufMax are the gVisor TCP window
	// range. The max is a 2.5 Gbit/s bandwidth-delay product at about
	// 50ms. Window scaling is on when the max is at least 65536; gVisor
	// has no separate switch for it.
	tcpBufMin = 4 << 10
	tcpBufDef = 1 << 20
	tcpBufMax = 16 << 20
)

// BufferSizes is SO_SNDBUF and SO_RCVBUF for one socketpair end.
// Each buffer holds at least 64 frames of mtu plus the Ethernet header.
// SO_RCVBUF is twice SO_SNDBUF, which is the minimum
// Virtualization.framework accepts before it drops frames. The send
// buffer is at least SocketBuf so a 1500-byte MTU does not shrink the
// queue. The kernel may clamp either value.
func BufferSizes(mtu int) (snd, rcv int) {
	if mtu <= 0 {
		mtu = MTU
	}
	frame := mtu + EthernetHeaderBytes
	snd = 64 * frame
	if snd < SocketBuf {
		snd = SocketBuf
	}
	rcv = snd * 2
	if rcv < 64*frame {
		rcv = 64 * frame
	}
	return snd, rcv
}

// GatewayIP is the synthetic gateway. DHCP, DNS, and ARP for this address
// stay inside the supervisor. Every other port is a hard deny.
var GatewayIP = net.IPv4(100, 64, 0, 1).To4()

// GuestIP is the stable per-slot lease. Every boot of this slot, whatever
// MAC the VM presents, is offered this address. A pool keyed by MAC would
// exhaust across a few hundred fresh MACs; a slot has one guest.
var GuestIP = net.IPv4(100, 64, 0, 2).To4()

// GatewayMAC is the locally administered MAC of the synthetic gateway.
var GatewayMAC = net.HardwareAddr{0x02, 0x64, 0x00, 0x00, 0x00, 0x01}

var broadcastMAC = net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}

// SlotAddress returns the IPv4 lease for a guest MAC.
//
// The address does not depend on the MAC and does not consume a pool entry.
// Callers can boot hundreds of times with fresh MACs and always receive
// GuestIP. The MAC is accepted so a later per-MAC table can keep this
// signature; anti-spoofing still requires the frame source to be the MAC
// configured on the running gateway.
func SlotAddress(mac net.HardwareAddr) net.IP {
	return append(net.IP(nil), GuestIP...)
}
