package netgw

import "net"

// Action is what the gateway does with a parsed frame.
type Action uint8

const (
	// ActionDrop discards the frame.
	ActionDrop Action = iota
	// ActionARP is an ARP request the gateway may answer.
	ActionARP
	// ActionDHCP is a DHCP message from the slot MAC. It is not injected
	// into the stack: the reply is built here, and 0.0.0.0 is legal only
	// for this message.
	ActionDHCP
	// ActionIPv4 is a unicast IPv4 packet to deliver to the stack.
	ActionIPv4
	// ActionUnsupported passed the anti-spoof and ethertype checks but
	// v1 has no path for it. The gateway drops it. AllowIPv6 and
	// AllowVLAN select this instead of the plain ethertype drop.
	ActionUnsupported
)

// Filter is the per-slot anti-spoof check. It runs before gVisor sees a byte.
type Filter struct {
	GuestMAC   net.HardwareAddr
	GatewayMAC net.HardwareAddr
	GuestIP    net.IP
	AllowIPv6  bool
	AllowVLAN  bool
}

// Decide classifies one frame.
func (f Filter) Decide(fr Frame) (Action, string) {
	if !macEqual(fr.Src, f.GuestMAC) {
		return ActionDrop, "src mac"
	}
	switch fr.EtherType {
	case etherTypeIPv6:
		if !f.AllowIPv6 {
			return ActionDrop, "ipv6"
		}
		return ActionUnsupported, "ipv6"
	case etherTypeVLAN:
		if !f.AllowVLAN {
			return ActionDrop, "vlan"
		}
		return ActionUnsupported, "vlan"
	case etherTypeARP:
		return f.decideARP(fr)
	case etherTypeIPv4:
		return f.decideIPv4(fr)
	default:
		return ActionDrop, "ethertype"
	}
}

func (f Filter) decideARP(fr Frame) (Action, string) {
	if fr.ARP == nil {
		return ActionDrop, "arp"
	}
	if !macEqual(fr.ARP.SenderMAC, f.GuestMAC) {
		return ActionDrop, "arp sender mac"
	}
	if fr.ARP.Op != 1 {
		return ActionDrop, "arp op"
	}
	if !ip4Equal(fr.ARP.SenderIP, net.IPv4zero) && !ip4Equal(fr.ARP.SenderIP, f.GuestIP) {
		return ActionDrop, "arp sender ip"
	}
	if !macEqual(fr.Dst, f.GatewayMAC) && !macEqual(fr.Dst, broadcastMAC) {
		return ActionDrop, "arp dest"
	}
	return ActionARP, ""
}

func (f Filter) decideIPv4(fr Frame) (Action, string) {
	ip := fr.IPv4
	if ip == nil {
		return ActionDrop, "ipv4"
	}
	if ip.More || ip.Offset != 0 {
		return ActionDrop, "fragment"
	}
	dhcp := ip.UDP != nil && ip.UDP.Dst == dhcpServerPort && ip.UDP.Src == dhcpClientPort
	switch {
	case ip4Equal(ip.Src, net.IPv4zero):
		if !dhcp {
			return ActionDrop, "unspecified src"
		}
	case !ip4Equal(ip.Src, f.GuestIP):
		return ActionDrop, "src ip"
	}
	if dhcp {
		return ActionDHCP, ""
	}
	if !macEqual(fr.Dst, f.GatewayMAC) {
		return ActionDrop, "dest mac"
	}
	return ActionIPv4, ""
}

func ip4Equal(a, b net.IP) bool {
	aa := a.To4()
	bb := b.To4()
	if aa == nil || bb == nil {
		return false
	}
	return aa[0] == bb[0] && aa[1] == bb[1] && aa[2] == bb[2] && aa[3] == bb[3]
}
