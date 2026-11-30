package netpolicy

import (
	"net/netip"
	"strconv"
	"strings"
)

// IPInCIDRs reports whether ip is inside any prefix. Invalid prefixes are
// ignored. An invalid ip returns false.
func IPInCIDRs(ip string, cidrs []string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, cidr := range cidrs {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			continue
		}
		prefix = prefix.Masked()
		if prefix.IsValid() && prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// AllowAnswer reports whether a DNS answer of ip may be shown to the guest.
// allow-public refuses addresses inside DeniedCIDRs. deny refuses an
// address that no rule contains, ignoring protocol and port. Loopback,
// host addresses, and the synthetic gateway are not decided here.
func AllowAnswer(snap Snapshot, ip string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if snap.Egress.Mode == EgressAllowPublic {
		return !IPInCIDRs(addr.String(), snap.DeniedCIDRs)
	}
	if snap.Egress.Mode != EgressDeny {
		return false
	}
	for _, rule := range snap.Egress.Rules {
		if ruleContains(rule, addr) {
			return true
		}
	}
	return false
}

// AllowGuest is the v1 decision for a packet the guest sends, before any
// ClusterIP translation.
//
// allow-public permits addresses outside DeniedCIDRs, and also a service
// VIP key (ClusterIP, service port, protocol) even when that VIP is inside
// a denied prefix. It does not permit a direct dial to a backend pod IP.
// deny permits a destination only when an explicit allow rule matches.
// Explicit rules win over DeniedCIDRs, including 0.0.0.0/0. A service VIP
// does not bypass deny mode.
func AllowGuest(snap Snapshot, dstIP string, port int32, proto string) bool {
	canon, ok := canonicalProto(proto, true)
	if !ok || port < 1 || port > 65535 {
		return false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(dstIP))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if snap.Egress.Mode == EgressAllowPublic {
		if vip := findVIP(snap, addr, port, canon); vip != nil {
			return true
		}
		return !IPInCIDRs(addr.String(), snap.DeniedCIDRs)
	}
	return rulesMatch(snap.Egress.Rules, addr, port, canon)
}

// AllowedForward reports whether a guest dial that AllowGuest already
// accepted may be translated to backendIP:backendPort. The backend must
// be listed on that VIP key. This is how a private pod IP is reached
// without becoming a general allow.
func AllowedForward(snap Snapshot, guestIP string, guestPort int32, proto, backendIP string, backendPort int32) bool {
	if !AllowGuest(snap, guestIP, guestPort, proto) {
		return false
	}
	canon, ok := canonicalProto(proto, true)
	if !ok || backendPort < 1 || backendPort > 65535 {
		return false
	}
	guest, err := netip.ParseAddr(strings.TrimSpace(guestIP))
	if err != nil {
		return false
	}
	vip := findVIP(snap, guest.Unmap(), guestPort, canon)
	if vip == nil {
		return false
	}
	want := joinHostPort(backendIP, backendPort)
	for _, backend := range vip.Backends {
		if backend.Address == want {
			return true
		}
	}
	return false
}

func findVIP(snap Snapshot, ip netip.Addr, port int32, proto string) *ServiceVIP {
	key := vipKey(ip.String(), port, proto)
	for i := range snap.ServiceVIPs {
		if snap.ServiceVIPs[i].Key == key {
			return &snap.ServiceVIPs[i]
		}
	}
	return nil
}

func rulesMatch(rules []AllowRule, ip netip.Addr, port int32, proto string) bool {
	for _, rule := range rules {
		if !ruleContains(rule, ip) {
			continue
		}
		if rule.Protocol != "" && rule.Protocol != proto {
			continue
		}
		if len(rule.Ports) == 0 {
			return true
		}
		for _, span := range rule.Ports {
			end := span.EndPort
			if end == 0 {
				end = span.Port
			}
			if port >= span.Port && port <= end {
				return true
			}
		}
	}
	return false
}

func ruleContains(rule AllowRule, ip netip.Addr) bool {
	prefix, err := netip.ParsePrefix(rule.CIDR)
	if err != nil {
		return false
	}
	prefix = prefix.Masked()
	if !prefix.IsValid() || !prefix.Contains(ip) {
		return false
	}
	for _, except := range rule.Except {
		ex, err := netip.ParsePrefix(except)
		if err != nil {
			continue
		}
		ex = ex.Masked()
		if ex.IsValid() && ex.Contains(ip) {
			return false
		}
	}
	return true
}

func canonicalProto(p string, emptyIsTCP bool) (string, bool) {
	p = strings.ToUpper(strings.TrimSpace(p))
	if p == "" {
		if emptyIsTCP {
			return "TCP", true
		}
		return "", true
	}
	switch p {
	case "TCP", "UDP", "SCTP":
		return p, true
	default:
		return "", false
	}
}

func vipKey(ip string, port int32, proto string) string {
	return joinHostPort(ip, port) + "/" + proto
}

func joinHostPort(ip string, port int32) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ip + ":" + strconv.FormatInt(int64(port), 10)
	}
	addr = addr.Unmap()
	host := addr.String()
	if addr.Is6() {
		return "[" + host + "]:" + strconv.FormatInt(int64(port), 10)
	}
	return host + ":" + strconv.FormatInt(int64(port), 10)
}

func parseVIPKey(key string) (ip string, port int32, proto string, ok bool) {
	slash := strings.LastIndex(key, "/")
	if slash <= 0 || slash == len(key)-1 {
		return "", 0, "", false
	}
	proto, good := canonicalProto(key[slash+1:], true)
	if !good {
		return "", 0, "", false
	}
	hostport := key[:slash]
	var portStr string
	if strings.HasPrefix(hostport, "[") {
		end := strings.Index(hostport, "]")
		if end < 0 || end+1 >= len(hostport) || hostport[end+1] != ':' {
			return "", 0, "", false
		}
		ip = hostport[1:end]
		portStr = hostport[end+2:]
	} else {
		colon := strings.LastIndex(hostport, ":")
		if colon <= 0 {
			return "", 0, "", false
		}
		ip = hostport[:colon]
		portStr = hostport[colon+1:]
	}
	n, err := strconv.Atoi(portStr)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, "", false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return "", 0, "", false
	}
	return addr.Unmap().String(), int32(n), proto, true
}

func hostPrefix(ip string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()
	bits := 32
	if addr.Is6() {
		bits = 128
	}
	return netip.PrefixFrom(addr, bits).String(), true
}
