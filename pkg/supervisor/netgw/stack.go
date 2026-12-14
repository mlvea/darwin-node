package netgw

import (
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// linkEP is the gVisor NIC. Inbound IP packets are injected with the
// Ethernet header already removed. Outbound packets gain an Ethernet
// header here and are written to the socketpair as one datagram.
type linkEP struct {
	mtu      uint32
	mac      tcpip.LinkAddress
	guestMAC tcpip.LinkAddress

	mu   sync.RWMutex
	disp stack.NetworkDispatcher

	writeMu sync.Mutex
	write   func([]byte) error
}

func newLinkEP(mtu uint32, mac, guest net.HardwareAddr, write func([]byte) error) *linkEP {
	return &linkEP{
		mtu:      mtu,
		mac:      tcpip.LinkAddress(append(net.HardwareAddr(nil), mac...)),
		guestMAC: tcpip.LinkAddress(append(net.HardwareAddr(nil), guest...)),
		write:    write,
	}
}

func (e *linkEP) ARPHardwareType() header.ARPHardwareType { return header.ARPHardwareEther }
func (e *linkEP) MTU() uint32                             { return e.mtu }
func (e *linkEP) SetMTU(mtu uint32)                       { e.mtu = mtu }
func (e *linkEP) MaxHeaderLength() uint16                 { return header.EthernetMinimumSize }
func (e *linkEP) LinkAddress() tcpip.LinkAddress          { return e.mac }
func (e *linkEP) SetLinkAddress(addr tcpip.LinkAddress)   { e.mac = addr }

func (e *linkEP) Capabilities() stack.LinkEndpointCapabilities {
	// RX offload: virtio may present a zero checksum. TX checksums are
	// still computed. Resolution is not required: this endpoint writes
	// the guest MAC itself and answers ARP before the stack sees it.
	return stack.CapabilityRXChecksumOffload
}

func (e *linkEP) Attach(d stack.NetworkDispatcher) {
	e.mu.Lock()
	e.disp = d
	e.mu.Unlock()
}

func (e *linkEP) IsAttached() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.disp != nil
}

func (e *linkEP) Wait()                                {}
func (e *linkEP) AddHeader(*stack.PacketBuffer)        {}
func (e *linkEP) ParseHeader(*stack.PacketBuffer) bool { return true }
func (e *linkEP) Close()                               {}
func (e *linkEP) SetOnCloseAction(func())              {}

func (e *linkEP) WritePackets(pkts stack.PacketBufferList) (int, tcpip.Error) {
	n := 0
	for _, pkt := range pkts.AsSlice() {
		if err := e.writePacket(pkt); err != nil {
			return n, &tcpip.ErrAborted{}
		}
		n++
	}
	return n, nil
}

func (e *linkEP) writePacket(pkt *stack.PacketBuffer) error {
	dst := e.guestMAC
	if pkt.EgressRoute.RemoteLinkAddress != "" {
		dst = pkt.EgressRoute.RemoteLinkAddress
	}
	src := e.mac
	if pkt.EgressRoute.LocalLinkAddress != "" {
		src = pkt.EgressRoute.LocalLinkAddress
	}
	proto := pkt.NetworkProtocolNumber
	if proto == 0 {
		proto = header.IPv4ProtocolNumber
	}
	eth := header.Ethernet(pkt.LinkHeader().Push(header.EthernetMinimumSize))
	eth.Encode(&header.EthernetFields{SrcAddr: src, DstAddr: dst, Type: proto})
	view := pkt.ToView()
	raw := append([]byte(nil), view.AsSlice()...)
	view.Release()
	return e.writeDatagram(raw)
}

func (e *linkEP) writeDatagram(raw []byte) error {
	if e.write == nil {
		return errors.New("netgw: link closed")
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	var last error
	for i := 0; i < 8; i++ {
		err := e.write(raw)
		if err == nil {
			return nil
		}
		last = err
		if !retryWrite(err) {
			return err
		}
		time.Sleep(time.Duration(i+1) * time.Millisecond)
	}
	return last
}

func retryWrite(err error) bool {
	return errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.ENOBUFS) || errors.Is(err, unix.EINTR)
}

func (e *linkEP) inject(proto tcpip.NetworkProtocolNumber, ip []byte) {
	e.mu.RLock()
	d := e.disp
	e.mu.RUnlock()
	if d == nil {
		return
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(append([]byte(nil), ip...)),
	})
	d.DeliverNetworkPacket(proto, pkt)
	pkt.DecRef()
}

func tcpipAddr(ip net.IP) tcpip.Address {
	v4 := ip.To4()
	if v4 == nil {
		return tcpip.Address{}
	}
	return tcpip.AddrFrom4([4]byte{v4[0], v4[1], v4[2], v4[3]})
}

func addrIP(a tcpip.Address) net.IP {
	if a.Len() != 4 {
		return nil
	}
	b := a.As4()
	return net.IP{b[0], b[1], b[2], b[3]}
}

const nicID tcpip.NICID = 1

var _ stack.LinkEndpoint = (*linkEP)(nil)

func newStack(ep *linkEP, gatewayIP net.IP, prefix int) (*stack.Stack, error) {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	if err := s.CreateNIC(nicID, ep); err != nil {
		return nil, errors.New(err.String())
	}
	if err := s.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpipAddr(gatewayIP).WithPrefix(),
	}, stack.AddressProperties{}); err != nil {
		s.Destroy()
		return nil, errors.New(err.String())
	}
	netIP := gatewayIP.To4()
	maskBytes := net.CIDRMask(prefix, 32)
	if netIP == nil || maskBytes == nil {
		s.Destroy()
		return nil, errors.New("netgw: gateway prefix")
	}
	var base [4]byte
	for i := 0; i < 4; i++ {
		base[i] = netIP[i] & maskBytes[i]
	}
	mask := tcpip.MaskFromBytes(maskBytes)
	subnet, nerr := tcpip.NewSubnet(tcpip.AddrFrom4(base), mask)
	if nerr != nil {
		s.Destroy()
		return nil, nerr
	}
	s.SetRouteTable([]tcpip.Route{{Destination: subnet, NIC: nicID}})
	if err := s.SetPromiscuousMode(nicID, true); err != nil {
		s.Destroy()
		return nil, errors.New(err.String())
	}
	if err := s.SetSpoofing(nicID, true); err != nil {
		s.Destroy()
		return nil, errors.New(err.String())
	}
	if err := configureTCP(s); err != nil {
		s.Destroy()
		return nil, err
	}
	return s, nil
}

func configureTCP(s *stack.Stack) error {
	send := tcpip.TCPSendBufferSizeRangeOption{Min: tcpBufMin, Default: tcpBufDef, Max: tcpBufMax}
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &send); err != nil {
		return errors.New(err.String())
	}
	recv := tcpip.TCPReceiveBufferSizeRangeOption{Min: tcpBufMin, Default: tcpBufDef, Max: tcpBufMax}
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &recv); err != nil {
		return errors.New(err.String())
	}
	sack := tcpip.TCPSACKEnabled(true)
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil {
		return errors.New(err.String())
	}
	moderate := tcpip.TCPModerateReceiveBufferOption(true)
	if err := s.SetTransportProtocolOption(tcp.ProtocolNumber, &moderate); err != nil {
		return errors.New(err.String())
	}
	return nil
}
