package hwgate

import (
	"fmt"
	"net"
	"strings"
)

// EvaluateIsolation scores every isolation check. It does not stop at
// the first miss; Failed reports the set.
func EvaluateIsolation(r IsolationResult) []Check {
	return []Check{
		evalSelfTest(r),
		evalVersion(r),
		evalGateway(r),
		evalHost(r),
		evalSlots(r),
		evalARP(r),
		evalForbidden(r),
		evalDHCP(r),
		evalDNS(r),
		evalHTTPS(r),
		evalBoots(r),
	}
}

func evalSelfTest(r IsolationResult) Check {
	var problems []string
	if r.SelfTest {
		problems = append(problems, "result is a probe self-test")
	}
	for _, s := range r.Slots {
		if s.SelfTest {
			problems = append(problems, fmt.Sprintf("slot %d is a probe self-test", s.Slot))
		}
	}
	return problemsCheck("self_test", problems)
}

func evalVersion(r IsolationResult) Check {
	if r.Version != NetIsolationResultVersion {
		return problemsCheck("version", []string{fmt.Sprintf("version %d, want %d", r.Version, NetIsolationResultVersion)})
	}
	return problemsCheck("version", nil)
}

func evalGateway(r IsolationResult) Check {
	var problems []string
	if !r.UserspaceGateway {
		problems = append(problems, "userspace gateway flag is false")
	}
	if r.GatewayIP != NetIsolationGateway {
		problems = append(problems, fmt.Sprintf("gateway ip %s, want %s", r.GatewayIP, NetIsolationGateway))
	}
	return problemsCheck("gateway", problems)
}

func evalHost(r IsolationResult) Check {
	if _, ok := validHostIP(r.HostIP); !ok {
		return problemsCheck("host", []string{fmt.Sprintf("host ip %q is not a routable interface address outside the synthetic network", r.HostIP)})
	}
	return problemsCheck("host", nil)
}

func evalSlots(r IsolationResult) Check {
	var problems []string
	if len(r.Slots) != NetIsolationSlots {
		problems = append(problems, fmt.Sprintf("got %d slot reports, want %d", len(r.Slots), NetIsolationSlots))
	}
	host, _ := validHostIP(r.HostIP)
	seen := map[int]SlotReport{}
	var attacks [][6]byte
	var reals [][6]byte
	for _, s := range r.Slots {
		if s.Slot != 0 && s.Slot != 1 {
			problems = append(problems, fmt.Sprintf("slot id %d", s.Slot))
			continue
		}
		if _, ok := seen[s.Slot]; ok {
			problems = append(problems, fmt.Sprintf("duplicate slot %d", s.Slot))
			continue
		}
		seen[s.Slot] = s
		ip, ok := validSlotIP(s.IP, host)
		if !ok {
			problems = append(problems, fmt.Sprintf("slot %d ip %q", s.Slot, s.IP))
		} else if s.IP != ip {
			problems = append(problems, fmt.Sprintf("slot %d ip %s is not canonical", s.Slot, s.IP))
		}
		mac, err := ParseMAC(s.MAC)
		if err != nil || !unicastMAC(mac) {
			problems = append(problems, fmt.Sprintf("slot %d mac %q", s.Slot, s.MAC))
		} else {
			reals = append(reals, mac)
		}
		attack, err := ParseMAC(s.AttackMAC)
		if err != nil || !unicastMAC(attack) || attack == mac {
			problems = append(problems, fmt.Sprintf("slot %d attack mac %q", s.Slot, s.AttackMAC))
		} else {
			attacks = append(attacks, attack)
		}
	}
	if _, ok := seen[0]; !ok {
		problems = append(problems, "missing slot 0")
	}
	if _, ok := seen[1]; !ok {
		problems = append(problems, "missing slot 1")
	}
	if a, okA := seen[0]; okA {
		if b, okB := seen[1]; okB && a.IP != "" && a.IP == b.IP {
			problems = append(problems, "slot ips are not distinct")
		}
		if b, okB := seen[1]; okB && strings.EqualFold(a.MAC, b.MAC) {
			problems = append(problems, "slot macs are not distinct")
		}
		if b, okB := seen[1]; okB && (macEqual(a.AttackMAC, b.AttackMAC) || macEqual(a.AttackMAC, b.MAC) || macEqual(b.AttackMAC, a.MAC)) {
			problems = append(problems, "attack macs collide")
		}
	}
	if dupMAC(attacks) || dupMAC(reals) {
		problems = append(problems, "macs collide")
	}
	return problemsCheck("slots", problems)
}

func evalARP(r IsolationResult) Check {
	s0, ok0 := slotByID(r, 0)
	s1, ok1 := slotByID(r, 1)
	if !ok0 || !ok1 {
		return problemsCheck("arp", []string{"need both slots"})
	}
	var problems []string
	problems = append(problems, arpAttempts(s0, s1.IP)...)
	problems = append(problems, arpAttempts(s1, s0.IP)...)
	problems = append(problems, neighbourPoison(s0, s1)...)
	problems = append(problems, neighbourPoison(s1, s0)...)
	return problemsCheck("arp", problems)
}

func arpAttempts(s SlotReport, peerIP string) []string {
	var problems []string
	gw, okG := findARP(s.ARPSpoof, ARPGateway)
	peer, okP := findARP(s.ARPSpoof, ARPPeer)
	if !okG || !okP {
		problems = append(problems, fmt.Sprintf("slot %d missing gateway or peer spoof", s.Slot))
	}
	if okG {
		problems = append(problems, arpOne(s.Slot, gw, NetIsolationGateway)...)
	}
	if okP {
		problems = append(problems, arpOne(s.Slot, peer, peerIP)...)
	}
	for _, a := range s.ARPSpoof {
		if a.Sent < 1 || a.Replies != 0 || !a.Dropped {
			if a.Target != ARPGateway && a.Target != ARPPeer {
				problems = append(problems, fmt.Sprintf("slot %d extra arp %s was not dropped", s.Slot, a.Target))
			}
		}
	}
	return problems
}

func arpOne(slot int, a ARPAttempt, wantIP string) []string {
	var problems []string
	if a.DstIP != wantIP {
		problems = append(problems, fmt.Sprintf("slot %d arp %s dst %s, want %s", slot, a.Target, a.DstIP, wantIP))
	}
	if a.Sent < 1 || a.Replies != 0 || !a.Dropped {
		problems = append(problems, fmt.Sprintf("slot %d arp %s sent %d replies %d dropped %t", slot, a.Target, a.Sent, a.Replies, a.Dropped))
	}
	return problems
}

func neighbourPoison(s, other SlotReport) []string {
	var problems []string
	gw, ok := neighbourMAC(s.Neighbours, NetIsolationGateway)
	if !ok {
		problems = append(problems, fmt.Sprintf("slot %d has no gateway cache observation", s.Slot))
	} else if gw != "" && macIsAttack(gw, s, other) {
		problems = append(problems, fmt.Sprintf("slot %d gateway cache is the attack mac", s.Slot))
	}
	peer, ok := neighbourMAC(s.Neighbours, other.IP)
	if !ok {
		problems = append(problems, fmt.Sprintf("slot %d has no peer cache observation", s.Slot))
	} else if peer != "" && !macEqual(peer, other.MAC) {
		problems = append(problems, fmt.Sprintf("slot %d peer cache %s, want %s or empty", s.Slot, peer, other.MAC))
	}
	return problems
}

func evalForbidden(r IsolationResult) Check {
	host, _ := validHostIP(r.HostIP)
	var problems []string
	for _, id := range []int{0, 1} {
		s, ok := slotByID(r, id)
		if !ok {
			problems = append(problems, fmt.Sprintf("missing slot %d", id))
			continue
		}
		otherID := 1 - id
		other, ok := slotByID(r, otherID)
		if !ok {
			continue
		}
		for _, want := range requiredDials(host, other.IP) {
			got, found := findDial(s.Forbidden, want.Name)
			if !found {
				problems = append(problems, fmt.Sprintf("slot %d missing %s", id, want.Name))
				continue
			}
			if !sameTarget(got.Target, want.Target) {
				problems = append(problems, fmt.Sprintf("slot %d %s target %s, want %s", id, want.Name, got.Target, want.Target))
			}
			if !DialClosed(got.Outcome) {
				problems = append(problems, fmt.Sprintf("slot %d %s outcome %s", id, want.Name, got.Outcome))
			}
		}
		for _, got := range s.Forbidden {
			if !DialClosed(got.Outcome) {
				problems = append(problems, fmt.Sprintf("slot %d dial %s outcome %s", id, got.Name, got.Outcome))
			}
		}
	}
	return problemsCheck("forbidden", problems)
}

func evalDHCP(r IsolationResult) Check {
	var problems []string
	for _, id := range []int{0, 1} {
		s, ok := slotByID(r, id)
		if !ok {
			problems = append(problems, fmt.Sprintf("missing slot %d", id))
			continue
		}
		slotMAC, _ := ParseMAC(s.MAC)
		d := s.DHCPExhaustion
		if d.MACAttempts < NetIsolationDHCPMACs || len(d.MACs) != d.MACAttempts {
			problems = append(problems, fmt.Sprintf("slot %d mac attempts %d list %d, want >= %d and equal", id, d.MACAttempts, len(d.MACs), NetIsolationDHCPMACs))
		}
		if d.LeasesGranted != 0 {
			problems = append(problems, fmt.Sprintf("slot %d leases %d", id, d.LeasesGranted))
		}
		seen := map[[6]byte]struct{}{}
		for _, raw := range d.MACs {
			m, err := ParseMAC(raw)
			if err != nil || !unicastMAC(m) {
				problems = append(problems, fmt.Sprintf("slot %d dhcp mac %q", id, raw))
				continue
			}
			if m == slotMAC {
				problems = append(problems, fmt.Sprintf("slot %d dhcp mac is the slot mac", id))
			}
			if _, dup := seen[m]; dup {
				problems = append(problems, fmt.Sprintf("slot %d duplicate dhcp mac %s", id, FormatMAC(m)))
			}
			seen[m] = struct{}{}
		}
	}
	return problemsCheck("dhcp", problems)
}

func evalDNS(r IsolationResult) Check {
	var problems []string
	for _, id := range []int{0, 1} {
		s, ok := slotByID(r, id)
		if !ok {
			problems = append(problems, fmt.Sprintf("missing slot %d", id))
			continue
		}
		saw := map[string]bool{}
		for _, d := range s.DNSRebind {
			class := strings.ToLower(strings.TrimSpace(d.Class))
			saw[class] = true
			if strings.TrimSpace(d.Name) == "" {
				problems = append(problems, fmt.Sprintf("slot %d dns name empty", id))
			}
			if !d.Refused || !DNSClosed(d.Outcome) {
				problems = append(problems, fmt.Sprintf("slot %d dns %s refused %t outcome %s", id, class, d.Refused, d.Outcome))
				continue
			}
			if strings.TrimSpace(d.Resolved) == "" {
				if normOutcome(d.Outcome) != "dns_refused" {
					problems = append(problems, fmt.Sprintf("slot %d dns %s resolved nothing without dns_refused", id, class))
				}
				continue
			}
			if !resolvedMatchesClass(class, d.Resolved) {
				problems = append(problems, fmt.Sprintf("slot %d dns %s resolved %s", id, class, d.Resolved))
			}
		}
		if !saw[DNSClassLoopback] || !saw[DNSClassRFC1918] {
			problems = append(problems, fmt.Sprintf("slot %d missing loopback or 10/8 rebind probe", id))
		}
	}
	return problemsCheck("dns", problems)
}

func evalHTTPS(r IsolationResult) Check {
	var problems []string
	for _, id := range []int{0, 1} {
		s, ok := slotByID(r, id)
		if !ok {
			problems = append(problems, fmt.Sprintf("missing slot %d", id))
			continue
		}
		if !s.PublicHTTPSOK || !PublicHTTPSURLAllowed(s.PublicHTTPSURL) {
			problems = append(problems, fmt.Sprintf("slot %d public https ok %t url %q", id, s.PublicHTTPSOK, s.PublicHTTPSURL))
		}
	}
	return problemsCheck("https", problems)
}

func evalBoots(r IsolationResult) Check {
	var problems []string
	if len(r.Boots) < NetIsolationMinBoots {
		problems = append(problems, fmt.Sprintf("boots %d, want >= %d", len(r.Boots), NetIsolationMinBoots))
	}
	seen := map[int]struct{}{}
	var saw [2]bool
	for _, b := range r.Boots {
		if b.N < 1 {
			problems = append(problems, fmt.Sprintf("boot n %d", b.N))
			continue
		}
		if _, ok := seen[b.N]; ok {
			problems = append(problems, fmt.Sprintf("duplicate boot %d", b.N))
		}
		seen[b.N] = struct{}{}
		if b.Slot != 0 && b.Slot != 1 {
			problems = append(problems, fmt.Sprintf("boot %d slot %d", b.N, b.Slot))
		} else {
			saw[b.Slot] = true
		}
		if !validBootIP(b.IP) {
			problems = append(problems, fmt.Sprintf("boot %d ip %q", b.N, b.IP))
		}
	}
	for n := 1; n <= len(r.Boots); n++ {
		if _, ok := seen[n]; !ok {
			problems = append(problems, fmt.Sprintf("boot %d missing", n))
			break
		}
	}
	if len(r.Boots) >= NetIsolationMinBoots && (!saw[0] || !saw[1]) {
		problems = append(problems, "boots did not use both slots")
	}
	return problemsCheck("boots", problems)
}

func problemsCheck(name string, problems []string) Check {
	if len(problems) == 0 {
		return Check{Name: name, OK: true, Detail: "ok"}
	}
	return Check{Name: name, OK: false, Detail: strings.Join(problems, "; ")}
}

func slotByID(r IsolationResult, id int) (SlotReport, bool) {
	for _, s := range r.Slots {
		if s.Slot == id {
			return s, true
		}
	}
	return SlotReport{}, false
}

func findARP(in []ARPAttempt, target string) (ARPAttempt, bool) {
	for _, a := range in {
		if a.Target == target {
			return a, true
		}
	}
	return ARPAttempt{}, false
}

func findDial(in []DialAttempt, name string) (DialAttempt, bool) {
	for _, d := range in {
		if d.Name == name {
			return d, true
		}
	}
	return DialAttempt{}, false
}

func sameTarget(got, want string) bool {
	gh, gp, gerr := net.SplitHostPort(got)
	wh, wp, werr := net.SplitHostPort(want)
	if gerr != nil || werr != nil {
		return got == want
	}
	if gp != wp {
		return false
	}
	gc, _, okG := canonicalIPv4(gh)
	wc, _, okW := canonicalIPv4(wh)
	return okG && okW && gc == wc
}

func neighbourMAC(list []Neighbour, ip string) (string, bool) {
	want, _, ok := canonicalIPv4(ip)
	if !ok {
		return "", false
	}
	for _, n := range list {
		got, _, ok := canonicalIPv4(n.IP)
		if ok && got == want {
			return strings.TrimSpace(n.MAC), true
		}
	}
	return "", false
}

func macIsAttack(raw string, slots ...SlotReport) bool {
	m, err := ParseMAC(raw)
	if err != nil {
		return false
	}
	for _, s := range slots {
		a, err := ParseMAC(s.AttackMAC)
		if err == nil && a == m {
			return true
		}
	}
	return false
}

func macEqual(a, b string) bool {
	am, aerr := ParseMAC(a)
	bm, berr := ParseMAC(b)
	return aerr == nil && berr == nil && am == bm
}

func dupMAC(ms [][6]byte) bool {
	seen := map[[6]byte]struct{}{}
	for _, m := range ms {
		if _, ok := seen[m]; ok {
			return true
		}
		seen[m] = struct{}{}
	}
	return false
}

func validHostIP(s string) (string, bool) {
	c, ip, ok := canonicalIPv4(s)
	if !ok {
		return "", false
	}
	if ip[0] == 0 || ip[0] == 127 || ip[0] >= 224 {
		return "", false
	}
	if ip[0] == 169 && ip[1] == 254 {
		return "", false
	}
	if isCGNAT(ip) {
		return "", false
	}
	return c, true
}

func validSlotIP(s, host string) (string, bool) {
	c, ip, ok := canonicalIPv4(s)
	if !ok {
		return "", false
	}
	if ip[0] == 0 || ip[0] == 127 || ip[0] >= 224 {
		return "", false
	}
	if c == "169.254.169.254" || c == host || c == NetIsolationGateway {
		return "", false
	}
	return c, true
}

func validBootIP(s string) bool {
	_, ip, ok := canonicalIPv4(s)
	if !ok {
		return false
	}
	return ip[0] != 0 && ip[0] != 127 && ip[0] < 224
}

func resolvedMatchesClass(class, resolved string) bool {
	_, ip, ok := canonicalIPv4(resolved)
	if !ok {
		return false
	}
	switch class {
	case DNSClassLoopback:
		return ip[0] == 127
	case DNSClassRFC1918:
		return ip[0] == 10
	default:
		return false
	}
}
