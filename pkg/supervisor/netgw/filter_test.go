package netgw

import (
	"net"
	"testing"
)

func TestInternetChecksumKnownVector(t *testing.T) {
	hdr := []byte{
		0x45, 0x00, 0x00, 0x3c, 0x1c, 0x46, 0x40, 0x00, 0x40, 0x06, 0x00, 0x00,
		0xac, 0x10, 0x0a, 0x63, 0xac, 0x10, 0x0a, 0x0c,
	}
	if got := internetChecksum(hdr); got != 0xb1e6 {
		t.Fatalf("checksum %#x", got)
	}
}

func TestParseFrameNeverPanics(t *testing.T) {
	samples := [][]byte{
		nil,
		{1, 2, 3},
		make([]byte, 14),
		append(make([]byte, 14), 0, 1, 2),
	}
	for _, s := range samples {
		if _, err := ParseFrame(s); err != nil && len(s) >= 14 && s[12] == 0 && s[13] == 0 {
			t.Fatalf("unknown ethertype is a frame, not an error: %v", err)
		}
	}
}

func TestFilterDropsSpoofedAndForeignEtherTypes(t *testing.T) {
	mac := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x11}
	other := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x22}
	f := Filter{GuestMAC: mac, GatewayMAC: GatewayMAC, GuestIP: GuestIP}

	udp := udpPacket(GuestIP, net.ParseIP("192.0.2.1"), 40000, 80, []byte("x"))
	good := ethernet(GatewayMAC, mac, etherTypeIPv4, ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp))
	spoof := ethernet(GatewayMAC, other, etherTypeIPv4, ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp))
	v6 := ethernet(GatewayMAC, mac, etherTypeIPv6, []byte{0x60})
	vlan := ethernet(GatewayMAC, mac, etherTypeVLAN, []byte{0, 0, 0x08, 0x00})
	arp := arpRequest(mac, GuestIP, GatewayIP)
	arpSpoof := arpRequest(other, GuestIP, GatewayIP)

	cases := []struct {
		name string
		raw  []byte
		want Action
	}{
		{"ipv4", good, ActionIPv4},
		{"spoof mac", spoof, ActionDrop},
		{"ipv6", v6, ActionDrop},
		{"vlan", vlan, ActionDrop},
		{"arp", arp, ActionARP},
		{"arp spoof", arpSpoof, ActionDrop},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fr, err := ParseFrame(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			got, why := f.Decide(fr)
			if got != tc.want {
				t.Fatalf("action %d (%s), want %d", got, why, tc.want)
			}
		})
	}
}

func TestFilterDropsFragmentsAndUnspecifiedSource(t *testing.T) {
	mac := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x11}
	f := Filter{GuestMAC: mac, GatewayMAC: GatewayMAC, GuestIP: GuestIP}
	udp := udpPacket(GuestIP, net.ParseIP("192.0.2.1"), 1, 80, []byte("x"))
	ip := ipv4Packet(GuestIP, net.ParseIP("192.0.2.1"), protoUDP, 1, udp)
	ip[6] = 0x20 // more fragments
	fr, err := ParseFrame(ethernet(GatewayMAC, mac, etherTypeIPv4, ip))
	if err != nil {
		t.Fatal(err)
	}
	if act, why := f.Decide(fr); act != ActionDrop || why != "fragment" {
		t.Fatalf("%d %s", act, why)
	}

	udp0 := udpPacket(net.IPv4zero, net.IPv4bcast, 9, 9, []byte("x"))
	raw := ethernet(broadcastMAC, mac, etherTypeIPv4, ipv4Packet(net.IPv4zero, net.IPv4bcast, protoUDP, 1, udp0))
	fr, err = ParseFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if act, why := f.Decide(fr); act != ActionDrop || why != "unspecified src" {
		t.Fatalf("non-dhcp unspecified %d %s", act, why)
	}
}

func TestPolicyDialGate(t *testing.T) {
	p := NewPolicy()
	p.SetHostIPs([]net.IP{net.ParseIP("203.0.113.10"), net.ParseIP("::ffff:203.0.113.10")})
	if err := p.SetAllow([]string{"10.1.0.0/16", "192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ip   string
		port int
		ok   bool
	}{
		{"192.0.2.1", 443, true},
		{"1.1.1.1", 443, true},
		{"8.8.8.8", 53, true},
		{"10.1.2.3", 80, true},
		{"10.2.2.3", 80, false},
		{"192.168.1.1", 80, false},
		{"172.16.0.1", 80, false},
		{"100.64.1.1", 80, false},
		{"169.254.169.254", 80, false},
		{"127.0.0.1", 10250, false},
		{"127.0.0.1", 80, false},
		{"0.0.0.1", 80, false},
		{"255.255.255.255", 80, false},
		{"224.0.0.1", 80, false},
		{"203.0.113.10", 22, false},
		{"203.0.113.10", 10250, false},
		{"203.0.113.10", 5900, false},
		{"100.64.0.1", 53, true},
		{"100.64.0.1", 67, true},
		{"100.64.0.1", 80, false},
		{"::1", 80, false},
		{"::ffff:127.0.0.1", 10250, false},
		{"::ffff:169.254.169.254", 80, false},
	}
	for _, tc := range cases {
		proto := ProtoTCP
		if tc.port == 67 {
			proto = ProtoUDP
		}
		if tc.port == 53 {
			if !p.Allow(net.ParseIP(tc.ip), tc.port, ProtoUDP) && tc.ok {
				t.Fatalf("%s udp/53", tc.ip)
			}
		}
		got := p.Allow(net.ParseIP(tc.ip), tc.port, proto)
		if got != tc.ok {
			t.Fatalf("%s:%d allow=%v want %v", tc.ip, tc.port, got, tc.ok)
		}
	}
	if p.AnswerAllowed(net.ParseIP("127.0.0.1")) {
		t.Fatal("rebinding answer published")
	}
	if p.AnswerAllowed(net.ParseIP("169.254.169.254")) {
		t.Fatal("imds answer published")
	}
	if !p.AnswerAllowed(net.ParseIP("192.0.2.9")) {
		t.Fatal("public answer refused")
	}
	if !p.ClusterAnswer(net.ParseIP("10.96.0.10")) {
		t.Fatal("service vip must be publishable")
	}
	if p.ClusterAnswer(net.ParseIP("127.0.0.1")) || p.ClusterAnswer(net.ParseIP("100.64.0.1")) {
		t.Fatal("hard-blocked cluster answer")
	}
	wide := NewPolicy()
	if err := wide.SetAllow([]string{"0.0.0.0/0"}); err != nil {
		t.Fatal(err)
	}
	if wide.Allow(net.ParseIP("127.0.0.1"), 80, ProtoTCP) {
		t.Fatal("allow-all lifted loopback")
	}
	if !wide.Allow(net.ParseIP("10.9.9.9"), 80, ProtoTCP) {
		t.Fatal("allow-all did not lift 10/8")
	}
}

func TestClusterNameIsCaseInsensitive(t *testing.T) {
	c := &ClusterTable{}
	c.Set("Foo.Svc.Cluster.Local", net.ParseIP("10.96.0.10"))
	d := dnsServer{policy: NewPolicy(), cluster: c}
	resp := d.reply(dnsQuery(1, "FOO.SVC.CLUSTER.LOCAL", 1))
	if len(resp) < 4 || resp[3]&0x0f != 0 {
		t.Fatalf("rcode %d", resp[3])
	}
	ips := dnsAnswers(resp)
	if len(ips) != 1 || !ip4Equal(ips[0], net.ParseIP("10.96.0.10")) {
		t.Fatalf("answers %v", ips)
	}
}

func TestDHCPStableLeaseAcrossFreshMACs(t *testing.T) {
	for i := 0; i < 320; i++ {
		mac := net.HardwareAddr{0x02, byte(i >> 8), byte(i), 0x10, 0x20, 0x30}
		if !ip4Equal(SlotAddress(mac), GuestIP) {
			t.Fatalf("slot %d", i)
		}
		body := dhcpDiscoverBody(mac, uint32(i)+1)
		reply := dhcpReply(body, mac, GuestIP, GatewayIP, GatewayMAC, MTU)
		fr, err := ParseFrame(reply)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok := parseDHCPReply(fr.IPv4.UDP.Payload)
		if !ok || msg.kind != dhcpOffer || !ip4Equal(msg.yiaddr, GuestIP) {
			t.Fatalf("offer %+v ok=%v", msg, ok)
		}
	}
}

func dhcpDiscoverBody(mac net.HardwareAddr, xid uint32) []byte {
	g := &Guest{mac: mac}
	frame := g.dhcpPacket(dhcpDiscover, xid, nil)
	fr, err := ParseFrame(frame)
	if err != nil {
		panic(err)
	}
	return append([]byte(nil), fr.IPv4.UDP.Payload...)
}
