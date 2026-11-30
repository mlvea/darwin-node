package netgw

import (
	"encoding/binary"
	"fmt"
	"net"
)

// Frame is one Ethernet datagram. MAC and IP addresses are copies.
// L4 payloads alias the input buffer and are invalid after the caller
// reuses it.
type Frame struct {
	Dst, Src  net.HardwareAddr
	EtherType uint16
	ARP       *ARP
	IPv4      *IPv4
}

// ARP is an Ethernet/IPv4 ARP message.
type ARP struct {
	Op                uint16
	SenderMAC, TgtMAC net.HardwareAddr
	SenderIP, TgtIP   net.IP
}

// IPv4 is an IPv4 packet whose L4 header, when present, has been split off.
type IPv4 struct {
	Src, Dst net.IP
	Protocol uint8
	More     bool
	Offset   uint16
	UDP      *L4
	TCP      *TCP
}

// L4 is a UDP header plus its payload.
type L4 struct {
	Src, Dst uint16
	Payload  []byte
}

// TCP is a TCP header plus its payload. DataOff is the header length.
type TCP struct {
	Src, Dst uint16
	Seq, Ack uint32
	Flags    uint8
	Payload  []byte
}

// ParseFrame parses one Ethernet frame. It never panics. A non-nil error
// means the frame is too short or an IPv4/ARP header claims a length the
// buffer does not hold. Unknown EtherTypes return a frame with no L3 body
// so the filter can drop them with a reason.
func ParseFrame(b []byte) (Frame, error) {
	if len(b) < 14 {
		return Frame{}, fmt.Errorf("ethernet short")
	}
	fr := Frame{
		Dst:       copyMAC(b[0:6]),
		Src:       copyMAC(b[6:12]),
		EtherType: binary.BigEndian.Uint16(b[12:14]),
	}
	body := b[14:]
	switch fr.EtherType {
	case etherTypeARP:
		arp, err := parseARP(body)
		if err != nil {
			return Frame{}, err
		}
		fr.ARP = arp
	case etherTypeIPv4:
		ip, err := parseIPv4(body)
		if err != nil {
			return Frame{}, err
		}
		fr.IPv4 = ip
	}
	return fr, nil
}

func parseARP(b []byte) (*ARP, error) {
	if len(b) < 28 {
		return nil, fmt.Errorf("arp short")
	}
	if binary.BigEndian.Uint16(b[0:2]) != 1 || binary.BigEndian.Uint16(b[2:4]) != etherTypeIPv4 {
		return nil, fmt.Errorf("arp hardware")
	}
	if b[4] != 6 || b[5] != 4 {
		return nil, fmt.Errorf("arp length")
	}
	return &ARP{
		Op:        binary.BigEndian.Uint16(b[6:8]),
		SenderMAC: copyMAC(b[8:14]),
		SenderIP:  copyIP(b[14:18]),
		TgtMAC:    copyMAC(b[18:24]),
		TgtIP:     copyIP(b[24:28]),
	}, nil
}

func parseIPv4(b []byte) (*IPv4, error) {
	if len(b) < 20 {
		return nil, fmt.Errorf("ipv4 short")
	}
	if b[0]>>4 != 4 {
		return nil, fmt.Errorf("ipv4 version")
	}
	ihl := int(b[0]&0x0f) * 4
	if ihl < 20 || ihl > len(b) {
		return nil, fmt.Errorf("ipv4 ihl")
	}
	total := int(binary.BigEndian.Uint16(b[2:4]))
	if total < ihl || total > len(b) {
		return nil, fmt.Errorf("ipv4 length")
	}
	frag := binary.BigEndian.Uint16(b[6:8])
	ip := &IPv4{
		Src:      copyIP(b[12:16]),
		Dst:      copyIP(b[16:20]),
		Protocol: b[9],
		More:     frag&(1<<13) != 0,
		Offset:   frag & 0x1fff,
	}
	rest := b[ihl:total]
	if ip.More || ip.Offset != 0 {
		return ip, nil
	}
	switch ip.Protocol {
	case protoUDP:
		l4, err := parseUDP(rest)
		if err != nil {
			return nil, err
		}
		ip.UDP = l4
	case protoTCP:
		tcp, err := parseTCP(rest)
		if err != nil {
			return nil, err
		}
		ip.TCP = tcp
	}
	return ip, nil
}

func parseUDP(b []byte) (*L4, error) {
	if len(b) < 8 {
		return nil, fmt.Errorf("udp short")
	}
	n := int(binary.BigEndian.Uint16(b[4:6]))
	if n < 8 || n > len(b) {
		// A zero length is illegal. Trust the buffer when the length
		// field was left at zero by a checksum-offload path only if
		// the header itself is present; otherwise drop.
		if n != 0 {
			return nil, fmt.Errorf("udp length")
		}
		n = len(b)
	}
	return &L4{Src: binary.BigEndian.Uint16(b[0:2]), Dst: binary.BigEndian.Uint16(b[2:4]), Payload: b[8:n]}, nil
}

func parseTCP(b []byte) (*TCP, error) {
	if len(b) < 20 {
		return nil, fmt.Errorf("tcp short")
	}
	off := int(b[12]>>4) * 4
	if off < 20 || off > len(b) {
		return nil, fmt.Errorf("tcp offset")
	}
	return &TCP{
		Src:     binary.BigEndian.Uint16(b[0:2]),
		Dst:     binary.BigEndian.Uint16(b[2:4]),
		Seq:     binary.BigEndian.Uint32(b[4:8]),
		Ack:     binary.BigEndian.Uint32(b[8:12]),
		Flags:   b[13],
		Payload: b[off:],
	}, nil
}

func copyMAC(b []byte) net.HardwareAddr {
	out := make(net.HardwareAddr, len(b))
	copy(out, b)
	return out
}

func copyIP(b []byte) net.IP {
	out := make(net.IP, len(b))
	copy(out, b)
	return out
}

func macEqual(a, b net.HardwareAddr) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
