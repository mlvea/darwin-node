package netgw

import "encoding/binary"

// internetChecksum is the 16-bit one's complement sum used by IPv4, TCP,
// and UDP. A checksum stored back into the header makes a later sum of
// the same bytes 0xffff.
func internetChecksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func putChecksum(header []byte, field int) {
	binary.BigEndian.PutUint16(header[field:], 0)
	binary.BigEndian.PutUint16(header[field:], internetChecksum(header))
}

// transportChecksum covers the IPv4 pseudo-header plus the TCP or UDP
// segment. segment's checksum field must already be zero.
func transportChecksum(src, dst netIP4, proto uint8, segment []byte) uint16 {
	var sum uint32
	sum += uint32(binary.BigEndian.Uint16(src[0:2]))
	sum += uint32(binary.BigEndian.Uint16(src[2:4]))
	sum += uint32(binary.BigEndian.Uint16(dst[0:2]))
	sum += uint32(binary.BigEndian.Uint16(dst[2:4]))
	sum += uint32(proto)
	sum += uint32(len(segment))
	for i := 0; i+1 < len(segment); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(segment[i:]))
	}
	if len(segment)%2 == 1 {
		sum += uint32(segment[len(segment)-1]) << 8
	}
	for sum > 0xffff {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

type netIP4 = [4]byte
