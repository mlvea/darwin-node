package netgw

import (
	"net"
	"testing"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/seqnum"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

func TestConfigureTCPWindowAndSACK(t *testing.T) {
	ep := newLinkEP(MTU, GatewayMAC, net.HardwareAddr{0x02, 0, 0, 0, 0, 2}, func([]byte) error { return nil })
	s, err := newStack(ep, GatewayIP, PrefixLen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Destroy() })
	var send tcpip.TCPSendBufferSizeRangeOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &send); err != nil {
		t.Fatal(err)
	}
	if send.Min != tcpBufMin || send.Default != tcpBufDef || send.Max != tcpBufMax {
		t.Fatalf("send %+v", send)
	}
	var recv tcpip.TCPReceiveBufferSizeRangeOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &recv); err != nil {
		t.Fatal(err)
	}
	if recv.Min != tcpBufMin || recv.Default != tcpBufDef || recv.Max != tcpBufMax {
		t.Fatalf("recv %+v", recv)
	}
	var sack tcpip.TCPSACKEnabled
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil {
		t.Fatal(err)
	}
	if !sack {
		t.Fatal("SACK disabled")
	}
	var moderate tcpip.TCPModerateReceiveBufferOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &moderate); err != nil {
		t.Fatal(err)
	}
	if !moderate {
		t.Fatal("moderate receive buffer disabled")
	}
	if tcp.FindWndScale(seqnum.Size(tcpBufMax)) == 0 {
		t.Fatal("window scale is off for the receive-buffer max")
	}
}

func TestBufferSizesCover64Frames(t *testing.T) {
	for _, mtu := range []int{0, 1500, 9000, 16384, 32768} {
		snd, rcv := BufferSizes(mtu)
		frameMTU := mtu
		if frameMTU <= 0 {
			frameMTU = MTU
		}
		frame := frameMTU + EthernetHeaderBytes
		if snd < 64*frame || snd < SocketBuf || rcv < 2*snd || rcv < 64*frame {
			t.Fatalf("mtu %d snd %d rcv %d frame %d", mtu, snd, rcv, frame)
		}
	}
}
