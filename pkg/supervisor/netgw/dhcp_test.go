package netgw

import (
	"encoding/binary"
	"net"
	"testing"
)

func TestDHCPOption26OnOfferAndAck(t *testing.T) {
	mac := net.HardwareAddr{0x02, 0, 0, 0, 0, 9}
	body := dhcpDiscoverBody(mac, 7)
	reply := dhcpReply(body, mac, GuestIP, GatewayIP, GatewayMAC, 9000)
	if got := dhcpOpt(t, reply, optMTU); binary.BigEndian.Uint16(got) != 9000 {
		t.Fatalf("mtu %v", got)
	}
	zero := dhcpReply(body, mac, GuestIP, GatewayIP, GatewayMAC, 0)
	if got := dhcpOpt(t, zero, optMTU); binary.BigEndian.Uint16(got) != MTU {
		t.Fatalf("default mtu %v", got)
	}

	g := &Guest{mac: mac}
	frame := g.dhcpPacket(dhcpRequest, 9, net.ParseIP("10.0.0.9"))
	fr, err := ParseFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	nak := dhcpReply(fr.IPv4.UDP.Payload, mac, GuestIP, GatewayIP, GatewayMAC, 1500)
	nakFr, err := ParseFrame(nak)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := parseDHCPReply(nakFr.IPv4.UDP.Payload)
	if !ok || msg.kind != dhcpNak {
		t.Fatalf("nak %+v ok=%v", msg, ok)
	}
	if _, found := dhcpOption(nakFr.IPv4.UDP.Payload, optMTU); found {
		t.Fatal("NAK included option 26")
	}
}

func dhcpOpt(t *testing.T, frame []byte, code byte) []byte {
	t.Helper()
	fr, err := ParseFrame(frame)
	if err != nil {
		t.Fatal(err)
	}
	val, ok := dhcpOption(fr.IPv4.UDP.Payload, code)
	if !ok {
		t.Fatalf("option %d missing", code)
	}
	return val
}

func dhcpOption(b []byte, code byte) ([]byte, bool) {
	if len(b) < 240 {
		return nil, false
	}
	opts := b[240:]
	for len(opts) > 0 {
		c := opts[0]
		if c == optEnd {
			return nil, false
		}
		if c == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || int(opts[1]) > len(opts)-2 {
			return nil, false
		}
		n := int(opts[1])
		val := append([]byte(nil), opts[2:2+n]...)
		if c == code {
			return val, true
		}
		opts = opts[2+n:]
	}
	return nil, false
}
