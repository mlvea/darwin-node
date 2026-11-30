package netgw

import (
	"encoding/binary"
	"net"
)

func must4(ip net.IP) [4]byte {
	var out [4]byte
	if v4 := ip.To4(); v4 != nil {
		copy(out[:], v4)
	}
	return out
}

func putIP(dst []byte, ip net.IP) {
	a := must4(ip)
	copy(dst, a[:])
}

func appendIP(b []byte, ip net.IP) []byte {
	a := must4(ip)
	return append(b, a[:]...)
}

func ethernet(dst, src net.HardwareAddr, etherType uint16, payload []byte) []byte {
	frame := make([]byte, 14+len(payload))
	copy(frame[0:6], dst)
	copy(frame[6:12], src)
	binary.BigEndian.PutUint16(frame[12:14], etherType)
	copy(frame[14:], payload)
	if len(frame) < 60 {
		padded := make([]byte, 60)
		copy(padded, frame)
		return padded
	}
	return frame
}

func ipv4Packet(src, dst net.IP, proto uint8, id uint16, payload []byte) []byte {
	h := make([]byte, 20+len(payload))
	h[0] = 0x45
	binary.BigEndian.PutUint16(h[2:], uint16(len(h)))
	binary.BigEndian.PutUint16(h[4:], id)
	binary.BigEndian.PutUint16(h[6:], 0x4000)
	h[8] = 64
	h[9] = proto
	putIP(h[12:16], src)
	putIP(h[16:20], dst)
	putChecksum(h[:20], 10)
	copy(h[20:], payload)
	return h
}

func udpPacket(src, dst net.IP, sport, dport uint16, payload []byte) []byte {
	seg := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(seg[0:], sport)
	binary.BigEndian.PutUint16(seg[2:], dport)
	binary.BigEndian.PutUint16(seg[4:], uint16(len(seg)))
	copy(seg[8:], payload)
	c := transportChecksum(must4(src), must4(dst), protoUDP, seg)
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(seg[6:], c)
	return seg
}

func tcpSegment(src, dst net.IP, sport, dport uint16, seq, ack uint32, flags uint8, opts, payload []byte) []byte {
	if len(opts)%4 != 0 {
		padded := make([]byte, (len(opts)+3)&^3)
		copy(padded, opts)
		opts = padded
	}
	hdr := 20 + len(opts)
	seg := make([]byte, hdr+len(payload))
	binary.BigEndian.PutUint16(seg[0:], sport)
	binary.BigEndian.PutUint16(seg[2:], dport)
	binary.BigEndian.PutUint32(seg[4:], seq)
	binary.BigEndian.PutUint32(seg[8:], ack)
	seg[12] = byte(hdr/4) << 4
	seg[13] = flags
	binary.BigEndian.PutUint16(seg[14:], 65535)
	copy(seg[20:], opts)
	copy(seg[hdr:], payload)
	c := transportChecksum(must4(src), must4(dst), protoTCP, seg)
	binary.BigEndian.PutUint16(seg[16:], c)
	return seg
}

func arpRequest(srcMAC net.HardwareAddr, srcIP, dstIP net.IP) []byte {
	body := arpBody(1, srcMAC, srcIP, net.HardwareAddr{0, 0, 0, 0, 0, 0}, dstIP)
	return ethernet(broadcastMAC, srcMAC, etherTypeARP, body)
}

func arpReplyFrame(dstMAC, srcMAC net.HardwareAddr, srcIP, dstIP net.IP) []byte {
	body := arpBody(2, srcMAC, srcIP, dstMAC, dstIP)
	return ethernet(dstMAC, srcMAC, etherTypeARP, body)
}

func arpBody(op uint16, sha net.HardwareAddr, spa net.IP, tha net.HardwareAddr, tpa net.IP) []byte {
	b := make([]byte, 28)
	binary.BigEndian.PutUint16(b[0:], 1)
	binary.BigEndian.PutUint16(b[2:], etherTypeIPv4)
	b[4] = 6
	b[5] = 4
	binary.BigEndian.PutUint16(b[6:], op)
	copy(b[8:14], sha)
	putIP(b[14:18], spa)
	copy(b[18:24], tha)
	putIP(b[24:28], tpa)
	return b
}
