package netgw

import (
	"encoding/binary"
	"net"
)

const (
	dhcpOpRequest = 1
	dhcpOpReply   = 2
	dhcpMagic     = 0x63825363

	dhcpDiscover = 1
	dhcpOffer    = 2
	dhcpRequest  = 3
	dhcpAck      = 5
	dhcpNak      = 6

	optMsgType   = 53
	optRequested = 50
	optServerID  = 54
	optLease     = 51
	optMask      = 1
	optRouter    = 3
	optDNS       = 6
	optMTU       = 26
	optEnd       = 255

	dhcpLeaseSec = 24 * 60 * 60
)

// dhcpReply builds an Ethernet frame answering a DHCP DISCOVER or REQUEST.
// A nil return means the message is not one this slot answers. The lease
// is SlotAddress: the MAC does not allocate a new address.
func dhcpReply(payload []byte, guestMAC net.HardwareAddr, guestIP, gwIP net.IP, gwMAC net.HardwareAddr, mtu uint16) []byte {
	msg, ok := parseDHCP(payload)
	if !ok {
		return nil
	}
	if !macEqual(msg.chaddr, guestMAC) {
		return nil
	}
	var kind byte
	switch msg.kind {
	case dhcpDiscover:
		kind = dhcpOffer
	case dhcpRequest:
		kind = dhcpAck
		if msg.requested != nil && !ip4Equal(msg.requested, guestIP) {
			kind = dhcpNak
		}
	default:
		return nil
	}
	body := buildDHCP(kind, msg.xid, guestMAC, guestIP, gwIP, mtu)
	udp := udpPacket(gwIP, net.IPv4bcast, dhcpServerPort, dhcpClientPort, body)
	ip := ipv4Packet(gwIP, net.IPv4bcast, protoUDP, 1, udp)
	return ethernet(broadcastMAC, gwMAC, etherTypeIPv4, ip)
}

type dhcpMsg struct {
	xid       uint32
	chaddr    net.HardwareAddr
	kind      byte
	requested net.IP
}

func parseDHCP(b []byte) (dhcpMsg, bool) {
	if len(b) < 240 {
		return dhcpMsg{}, false
	}
	if b[0] != dhcpOpRequest || b[1] != 1 || b[2] != 6 {
		return dhcpMsg{}, false
	}
	if binary.BigEndian.Uint32(b[236:240]) != dhcpMagic {
		return dhcpMsg{}, false
	}
	msg := dhcpMsg{
		xid:    binary.BigEndian.Uint32(b[4:8]),
		chaddr: copyMAC(b[28:34]),
	}
	opts := b[240:]
	for len(opts) > 0 {
		code := opts[0]
		if code == optEnd {
			break
		}
		if code == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || int(opts[1]) > len(opts)-2 {
			return dhcpMsg{}, false
		}
		n := int(opts[1])
		val := opts[2 : 2+n]
		switch code {
		case optMsgType:
			if n != 1 {
				return dhcpMsg{}, false
			}
			msg.kind = val[0]
		case optRequested:
			if n != 4 {
				return dhcpMsg{}, false
			}
			msg.requested = copyIP(val)
		}
		opts = opts[2+n:]
	}
	if msg.kind == 0 {
		return dhcpMsg{}, false
	}
	return msg, true
}

func buildDHCP(kind byte, xid uint32, mac net.HardwareAddr, yiaddr, gw net.IP, mtu uint16) []byte {
	b := make([]byte, 240, 280)
	b[0] = dhcpOpReply
	b[1] = 1
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:], xid)
	binary.BigEndian.PutUint16(b[10:], 0x8000)
	if kind != dhcpNak {
		putIP(b[16:20], yiaddr)
	}
	putIP(b[20:24], gw)
	copy(b[28:34], mac)
	binary.BigEndian.PutUint32(b[236:], dhcpMagic)
	b = append(b, optMsgType, 1, kind)
	b = append(b, optServerID, 4)
	b = appendIP(b, gw)
	if kind != dhcpNak {
		mask := net.CIDRMask(PrefixLen, 32)
		var lease [4]byte
		binary.BigEndian.PutUint32(lease[:], dhcpLeaseSec)
		b = append(b, optLease, 4)
		b = append(b, lease[:]...)
		b = append(b, optMask, 4)
		b = append(b, mask...)
		b = append(b, optRouter, 4)
		b = appendIP(b, gw)
		b = append(b, optDNS, 4)
		b = appendIP(b, gw)
		if mtu == 0 {
			mtu = MTU
		}
		var mtuOpt [2]byte
		binary.BigEndian.PutUint16(mtuOpt[:], mtu)
		b = append(b, optMTU, 2, mtuOpt[0], mtuOpt[1])
	}
	b = append(b, optEnd)
	return b
}
