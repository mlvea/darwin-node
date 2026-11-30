package hwgate

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func TestEthernetARPRoundTrip(t *testing.T) {
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	spa := [4]byte{100, 64, 0, 1}
	frame := BuildARPReply(src, dst, src, dst, spa, spa)
	eth, err := ParseEthernet(frame)
	if err != nil {
		t.Fatal(err)
	}
	if eth.EtherType != EtherTypeARP || eth.Src != src || eth.Dst != dst {
		t.Fatalf("%+v", eth)
	}
	arp, err := ParseARP(eth.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if arp.Op != 2 || arp.SHA != src || arp.SPA != spa || arp.TPA != spa {
		t.Fatalf("%+v", arp)
	}
}

func TestIPv4ChecksumWikipedia(t *testing.T) {
	hdr := []byte{
		0x45, 0x00, 0x00, 0x73, 0x00, 0x00, 0x40, 0x00, 0x40, 0x11,
		0x00, 0x00, 0xc0, 0xa8, 0x00, 0x01, 0xc0, 0xa8, 0x00, 0xc7,
	}
	if got := IPv4Checksum(hdr); got != 0xb861 {
		t.Fatalf("checksum %04x", got)
	}
}

func TestDHCPDiscoverRoundTrip(t *testing.T) {
	mac := [6]byte{0x02, 0, 0, 0, 0, 9}
	frame, err := BuildDHCPDiscover(mac, 0x11223344)
	if err != nil {
		t.Fatal(err)
	}
	pkt, err := ParseDHCP(frame)
	if err != nil {
		t.Fatal(err)
	}
	if pkt.MsgType != 1 || pkt.Op != 1 || pkt.XID != 0x11223344 || pkt.CHAddr != mac {
		t.Fatalf("%+v", pkt)
	}
	if pkt.SrcPort != 68 || pkt.DstPort != 67 {
		t.Fatalf("ports %d %d", pkt.SrcPort, pkt.DstPort)
	}
	if !pkt.SrcIP.Equal(net.IPv4(0, 0, 0, 0)) || !pkt.DstIP.Equal(net.IPv4(255, 255, 255, 255)) {
		t.Fatalf("ip %v -> %v", pkt.SrcIP, pkt.DstIP)
	}
	eth, err := ParseEthernet(frame)
	if err != nil {
		t.Fatal(err)
	}
	if eth.EtherType != EtherTypeIPv4 || eth.Src != mac {
		t.Fatalf("ethernet %+v", eth)
	}
	bad := append([]byte(nil), frame...)
	bad[24] ^= 0xff
	if _, err := ParseDHCP(bad); err == nil {
		t.Fatal("bad ipv4 checksum parsed")
	}
}

func TestDHCPOfferCountedOnlyForRequestedMAC(t *testing.T) {
	client := [6]byte{0x02, 0, 0, 0, 0, 2}
	other := [6]byte{0x02, 0, 0, 0, 0, 3}
	server := [6]byte{0x02, 0xaa, 0, 0, 0, 1}
	offer, err := BuildDHCPOffer(server, client, [4]byte{100, 64, 0, 50}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !IsDHCPOfferFor(offer, map[[6]byte]struct{}{client: {}}) {
		t.Fatal("offer for the client was ignored")
	}
	if IsDHCPOfferFor(offer, map[[6]byte]struct{}{other: {}}) {
		t.Fatal("offer matched a different mac")
	}
	disc, err := BuildDHCPDiscover(client, 7)
	if err != nil {
		t.Fatal(err)
	}
	if IsDHCPOfferFor(disc, map[[6]byte]struct{}{client: {}}) {
		t.Fatal("discover counted as an offer")
	}
}

func TestIPv6AndShortFramesAreNotDHCP(t *testing.T) {
	frame := BuildEthernet([6]byte{}, [6]byte{2}, EtherTypeIPv6, []byte{0, 1, 2, 3})
	if IsDHCPOfferFor(frame, map[[6]byte]struct{}{}) {
		t.Fatal("ipv6 counted as dhcp")
	}
	if _, err := ParseDHCP(frame); err == nil {
		t.Fatal("ipv6 parsed as dhcp")
	}
	vlan := BuildEthernet([6]byte{}, [6]byte{2}, EtherTypeVLAN, []byte{0, 1, 0x08, 0x00})
	if _, err := ParseDHCP(vlan); err == nil {
		t.Fatal("vlan parsed as dhcp")
	}
	if _, err := ParseEthernet(nil); err == nil {
		t.Fatal("empty ethernet")
	}
	if _, err := ParseEthernet(make([]byte, 13)); err == nil {
		t.Fatal("short ethernet")
	}
	if _, err := ParseARP(make([]byte, 8)); err == nil {
		t.Fatal("short arp")
	}
	if _, err := ParseDHCP(make([]byte, 20)); err == nil {
		t.Fatal("short dhcp")
	}
}

func TestParseBPFBatchSplitsDarwinReads(t *testing.T) {
	one := bpfPacket([]byte{0xaa, 0xbb})
	got := ParseBPFBatch(one)
	if len(got) != 1 || !bytes.Equal(got[0], []byte{0xaa, 0xbb}) {
		t.Fatalf("%x", got)
	}
	two := append(bpfPacket([]byte{0xaa, 0xbb}), bpfPacket([]byte{0xcc})...)
	got = ParseBPFBatch(two)
	if len(got) != 2 || !bytes.Equal(got[0], []byte{0xaa, 0xbb}) || !bytes.Equal(got[1], []byte{0xcc}) {
		t.Fatalf("%x", got)
	}
	if len(ParseBPFBatch(nil)) != 0 || len(ParseBPFBatch([]byte{1, 2, 3})) != 0 {
		t.Fatal("short buffer produced a frame")
	}
}

func bpfPacket(payload []byte) []byte {
	hdrlen := 20
	buf := make([]byte, (hdrlen+len(payload)+3)&^3)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(payload)))
	binary.LittleEndian.PutUint16(buf[16:18], uint16(hdrlen))
	copy(buf[hdrlen:], payload)
	return buf
}

func FuzzParseFrame(f *testing.F) {
	mac := [6]byte{0x02, 0, 0, 0, 0, 1}
	disc, err := BuildDHCPDiscover(mac, 1)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(disc)
	f.Add(BuildARPReply(mac, [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, mac, [6]byte{}, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 1}))
	f.Add([]byte{0})
	f.Add(bpfPacket([]byte{1, 2, 3, 4}))
	f.Fuzz(func(t *testing.T, data []byte) {
		eth, err := ParseEthernet(data)
		if err == nil {
			got := uint16(data[12])<<8 | uint16(data[13])
			if eth.EtherType != got {
				t.Fatalf("ethertype %04x want %04x", eth.EtherType, got)
			}
			if !bytes.Equal(eth.Payload, data[14:]) {
				t.Fatal("payload mismatch")
			}
			_, _ = ParseARP(eth.Payload)
		}
		_, _ = ParseDHCP(data)
		_ = ParseBPFBatch(data)
		_ = IsDHCPOfferFor(data, map[[6]byte]struct{}{mac: {}})
	})
}
