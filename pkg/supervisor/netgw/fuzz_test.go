package netgw

import (
	"net"
	"testing"
)

func FuzzFrame(f *testing.F) {
	mac := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x11}
	f.Add([]byte(nil))
	f.Add(make([]byte, 14))
	f.Add(arpRequest(mac, GuestIP, GatewayIP))
	udp := udpPacket(GuestIP, net.ParseIP("192.0.2.1"), 40000, 53, []byte{0, 1})
	f.Add(ethernet(GatewayMAC, mac, etherTypeIPv4, ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp)))
	f.Add(ethernet(GatewayMAC, mac, etherTypeIPv6, []byte{0x60, 0, 0, 0}))
	f.Add(ethernet(GatewayMAC, mac, etherTypeVLAN, []byte{0, 0}))
	f.Add(append([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02, 0, 0, 0, 0, 1, 0x08, 0x00}, make([]byte, 10)...))
	filter := Filter{GuestMAC: mac, GatewayMAC: GatewayMAC, GuestIP: GuestIP}
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := ParseFrame(b)
		if err != nil {
			return
		}
		filter.Decide(fr)
	})
}
