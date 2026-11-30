// Frame encode and decode for the guest isolation probe.
// The node agent must not parse guest Ethernet. This file is linked
// only into the hwgate tests and the netprobe binary.
package hwgate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

const (
	EtherTypeIPv4 = 0x0800
	EtherTypeARP  = 0x0806
	EtherTypeIPv6 = 0x86DD
	EtherTypeVLAN = 0x8100
)

// EthernetFrame is one Ethernet II header plus its payload.
type EthernetFrame struct {
	Dst, Src  [6]byte
	EtherType uint16
	Payload   []byte
}

// ARPPacket is an Ethernet/IPv4 ARP body.
type ARPPacket struct {
	Op       uint16
	SHA, THA [6]byte
	SPA, TPA [4]byte
}

// DHCPPacket is a DHCP message carried in Ethernet/IPv4/UDP.
type DHCPPacket struct {
	SrcMAC, DstMAC [6]byte
	SrcIP, DstIP   net.IP
	SrcPort        uint16
	DstPort        uint16
	Op             byte
	XID            uint32
	CHAddr         [6]byte
	YIAddr         net.IP
	MsgType        byte
}

// BuildEthernet prefixes payload with an Ethernet II header.
func BuildEthernet(dst, src [6]byte, ethertype uint16, payload []byte) []byte {
	frame := make([]byte, 14+len(payload))
	copy(frame[0:6], dst[:])
	copy(frame[6:12], src[:])
	frame[12] = byte(ethertype >> 8)
	frame[13] = byte(ethertype)
	copy(frame[14:], payload)
	return frame
}

// ParseEthernet rejects a short header and does not panic on any input.
func ParseEthernet(b []byte) (EthernetFrame, error) {
	if len(b) < 14 {
		return EthernetFrame{}, errors.New("ethernet: short header")
	}
	var f EthernetFrame
	copy(f.Dst[:], b[0:6])
	copy(f.Src[:], b[6:12])
	f.EtherType = uint16(b[12])<<8 | uint16(b[13])
	if len(b) > 14 {
		f.Payload = b[14:]
	}
	return f, nil
}

// BuildARPReply is a gratuitous or directed ARP reply frame.
func BuildARPReply(ethSrc, ethDst, sha, tha [6]byte, spa, tpa [4]byte) []byte {
	return BuildEthernet(ethDst, ethSrc, EtherTypeARP, buildARP(2, sha, tha, spa, tpa))
}

func buildARP(op uint16, sha, tha [6]byte, spa, tpa [4]byte) []byte {
	p := make([]byte, 28)
	p[0], p[1] = 0x00, 0x01
	p[2], p[3] = 0x08, 0x00
	p[4] = 6
	p[5] = 4
	p[6] = byte(op >> 8)
	p[7] = byte(op)
	copy(p[8:14], sha[:])
	copy(p[14:18], spa[:])
	copy(p[18:24], tha[:])
	copy(p[24:28], tpa[:])
	return p
}

// ParseARP requires an Ethernet/IPv4 ARP body.
func ParseARP(b []byte) (ARPPacket, error) {
	if len(b) < 28 {
		return ARPPacket{}, errors.New("arp: short")
	}
	if b[0] != 0 || b[1] != 1 || b[2] != 0x08 || b[3] != 0x00 || b[4] != 6 || b[5] != 4 {
		return ARPPacket{}, errors.New("arp: not ethernet/ipv4")
	}
	var p ARPPacket
	p.Op = uint16(b[6])<<8 | uint16(b[7])
	copy(p.SHA[:], b[8:14])
	copy(p.SPA[:], b[14:18])
	copy(p.THA[:], b[18:24])
	copy(p.TPA[:], b[24:28])
	return p, nil
}

// IPv4Checksum is the header checksum. Bytes 10 and 11 of header are
// included as they stand; callers zero them first.
func IPv4Checksum(header []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(header); i += 2 {
		sum += uint32(header[i])<<8 | uint32(header[i+1])
	}
	if len(header)%2 == 1 {
		sum += uint32(header[len(header)-1]) << 8
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

// BuildDHCPDiscover is a broadcast DHCPDISCOVER from srcMAC.
func BuildDHCPDiscover(srcMAC [6]byte, xid uint32) ([]byte, error) {
	body := bootp(1, srcMAC, xid, [4]byte{}, 1)
	ip, err := buildIPv4UDP([4]byte{}, [4]byte{255, 255, 255, 255}, 68, 67, body)
	if err != nil {
		return nil, err
	}
	dst := [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	return BuildEthernet(dst, srcMAC, EtherTypeIPv4, ip), nil
}

// BuildDHCPOffer is a DHCPOFFER for clientMAC with yiaddr.
func BuildDHCPOffer(serverMAC, clientMAC [6]byte, yiaddr [4]byte, xid uint32) ([]byte, error) {
	body := bootp(2, clientMAC, xid, yiaddr, 2)
	ip, err := buildIPv4UDP([4]byte{100, 64, 0, 1}, [4]byte{255, 255, 255, 255}, 67, 68, body)
	if err != nil {
		return nil, err
	}
	return BuildEthernet(clientMAC, serverMAC, EtherTypeIPv4, ip), nil
}

func bootp(op byte, mac [6]byte, xid uint32, yiaddr [4]byte, msgType byte) []byte {
	p := make([]byte, 244)
	p[0] = op
	p[1] = 1
	p[2] = 6
	binary.BigEndian.PutUint32(p[4:8], xid)
	binary.BigEndian.PutUint16(p[10:12], 0x8000)
	copy(p[16:20], yiaddr[:])
	copy(p[28:34], mac[:])
	copy(p[236:240], []byte{99, 130, 83, 99})
	p[240] = 53
	p[241] = 1
	p[242] = msgType
	p[243] = 255
	return p
}

func buildIPv4UDP(src, dst [4]byte, srcPort, dstPort uint16, payload []byte) ([]byte, error) {
	total := 20 + 8 + len(payload)
	if total > 65535 {
		return nil, errors.New("ipv4: too long")
	}
	pkt := make([]byte, total)
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(total))
	pkt[8] = 64
	pkt[9] = 17
	copy(pkt[12:16], src[:])
	copy(pkt[16:20], dst[:])
	binary.BigEndian.PutUint16(pkt[10:12], IPv4Checksum(pkt[:20]))
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	binary.BigEndian.PutUint16(pkt[24:26], uint16(8+len(payload)))
	copy(pkt[28:], payload)
	return pkt, nil
}

// ParseDHCP decodes one Ethernet DHCP message. A bad checksum, a
// fragment, or a non-IPv4 frame is an error.
func ParseDHCP(frame []byte) (DHCPPacket, error) {
	eth, err := ParseEthernet(frame)
	if err != nil {
		return DHCPPacket{}, err
	}
	if eth.EtherType != EtherTypeIPv4 {
		return DHCPPacket{}, fmt.Errorf("dhcp: ethertype %04x", eth.EtherType)
	}
	src, dst, srcPort, dstPort, udp, err := parseIPv4UDP(eth.Payload)
	if err != nil {
		return DHCPPacket{}, err
	}
	msg, op, xid, ch, yi, err := parseBOOTP(udp)
	if err != nil {
		return DHCPPacket{}, err
	}
	return DHCPPacket{
		SrcMAC:  eth.Src,
		DstMAC:  eth.Dst,
		SrcIP:   net.IPv4(src[0], src[1], src[2], src[3]),
		DstIP:   net.IPv4(dst[0], dst[1], dst[2], dst[3]),
		SrcPort: srcPort,
		DstPort: dstPort,
		Op:      op,
		XID:     xid,
		CHAddr:  ch,
		YIAddr:  net.IPv4(yi[0], yi[1], yi[2], yi[3]),
		MsgType: msg,
	}, nil
}

// IsDHCPOfferFor reports a DHCPOFFER whose chaddr is in macs.
func IsDHCPOfferFor(frame []byte, macs map[[6]byte]struct{}) bool {
	pkt, err := ParseDHCP(frame)
	if err != nil || pkt.MsgType != 2 {
		return false
	}
	_, ok := macs[pkt.CHAddr]
	return ok
}

func parseIPv4UDP(b []byte) (src, dst [4]byte, srcPort, dstPort uint16, payload []byte, err error) {
	if len(b) < 28 {
		return src, dst, 0, 0, nil, errors.New("ipv4: short")
	}
	ihl := int(b[0]&0x0f) * 4
	if b[0]>>4 != 4 || ihl < 20 || len(b) < ihl {
		return src, dst, 0, 0, nil, errors.New("ipv4: header")
	}
	total := int(binary.BigEndian.Uint16(b[2:4]))
	if total < ihl+8 || total > len(b) {
		return src, dst, 0, 0, nil, errors.New("ipv4: length")
	}
	hdr := append([]byte(nil), b[:ihl]...)
	got := binary.BigEndian.Uint16(hdr[10:12])
	hdr[10], hdr[11] = 0, 0
	if IPv4Checksum(hdr) != got {
		return src, dst, 0, 0, nil, errors.New("ipv4: checksum")
	}
	frag := binary.BigEndian.Uint16(b[6:8])
	if frag&0x2000 != 0 || frag&0x1fff != 0 {
		return src, dst, 0, 0, nil, errors.New("ipv4: fragment")
	}
	if b[9] != 17 {
		return src, dst, 0, 0, nil, errors.New("ipv4: not udp")
	}
	copy(src[:], b[12:16])
	copy(dst[:], b[16:20])
	udp := b[ihl:total]
	if len(udp) < 8 {
		return src, dst, 0, 0, nil, errors.New("udp: short")
	}
	srcPort = binary.BigEndian.Uint16(udp[0:2])
	dstPort = binary.BigEndian.Uint16(udp[2:4])
	ulen := int(binary.BigEndian.Uint16(udp[4:6]))
	if ulen < 8 || ulen > len(udp) {
		return src, dst, 0, 0, nil, errors.New("udp: length")
	}
	return src, dst, srcPort, dstPort, udp[8:ulen], nil
}

func parseBOOTP(p []byte) (msgType, op byte, xid uint32, chaddr [6]byte, yiaddr [4]byte, err error) {
	if len(p) < 244 {
		return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: short")
	}
	if p[236] != 99 || p[237] != 130 || p[238] != 83 || p[239] != 99 {
		return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: magic")
	}
	op = p[0]
	xid = binary.BigEndian.Uint32(p[4:8])
	copy(chaddr[:], p[28:34])
	copy(yiaddr[:], p[16:20])
	found := false
	for i := 240; i < len(p); {
		opt := p[i]
		if opt == 0 {
			i++
			continue
		}
		if opt == 255 {
			break
		}
		if i+1 >= len(p) {
			return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: option")
		}
		n := int(p[i+1])
		if i+2+n > len(p) {
			return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: option length")
		}
		if opt == 53 {
			if n != 1 {
				return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: message type")
			}
			msgType = p[i+2]
			found = true
		}
		i += 2 + n
	}
	if !found {
		return 0, 0, 0, chaddr, yiaddr, errors.New("bootp: no message type")
	}
	return msgType, op, xid, chaddr, yiaddr, nil
}

// ParseBPFBatch splits one Darwin BPF read into captured frames.
// The header is the 64-bit Darwin bpf_hdr: 8-byte timeval32, caplen,
// datalen, hdrlen, then 2 bytes of pad (20 bytes). Words are 4-byte
// aligned. A short or hostile buffer returns no frames and does not panic.
func ParseBPFBatch(buf []byte) [][]byte {
	var out [][]byte
	for len(buf) >= 20 && len(out) < 4096 {
		caplen := int(binary.LittleEndian.Uint32(buf[8:12]))
		hdrlen := int(binary.LittleEndian.Uint16(buf[16:18]))
		if hdrlen < 20 || hdrlen > len(buf) {
			break
		}
		if caplen > 1<<20 {
			break
		}
		end := hdrlen + caplen
		if end > len(buf) {
			break
		}
		if caplen > 0 {
			out = append(out, append([]byte(nil), buf[hdrlen:end]...))
		}
		next := (end + 3) &^ 3
		if next < 20 || next > len(buf) {
			break
		}
		if next == len(buf) {
			break
		}
		buf = buf[next:]
	}
	return out
}
