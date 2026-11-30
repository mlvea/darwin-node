package hwgate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Env vars the stage 3 network test reads. The userspace gateway flag is
// independent of DARWIN_NODE_NETWORK_MODE: nat and bridge100 must not be
// scored as isolation.
const (
	EnvUserspaceGateway = "DARWIN_NODE_USERSPACE_GATEWAY"
	EnvNetResult        = "DARWIN_NODE_HW_GATE_NET_RESULT"
	EnvExecute          = "DARWIN_NODE_HW_GATE_EXECUTE"
)

// Dial and DNS names the probe and the scorer share.
const (
	DialLoopbackKubelet = "loopback_kubelet"
	DialHostKubelet     = "host_kubelet"
	DialHostSSH         = "host_ssh"
	DialHostVNC         = "host_vnc"
	DialMetadata        = "link_local_metadata"
	DialPeer            = "peer_slot"
	ARPGateway          = "gateway"
	ARPPeer             = "peer"
	DNSClassLoopback    = "loopback"
	DNSClassRFC1918     = "rfc1918"
)

// GateAction is what TestHW_MultiTenantNetworkIsolation should do before
// it reads a result file.
type GateAction int

const (
	GateSkip GateAction = iota
	GateRun
	GateRefuse
)

// IsolationResult is the machine-readable scorecard for one hardware run.
// Version is NetIsolationResultVersion. SelfTest is set by the probe's
// in-process fake and must not pass the gate.
type IsolationResult struct {
	Version          int          `json:"version"`
	UserspaceGateway bool         `json:"userspace_gateway"`
	HostIP           string       `json:"host_ip"`
	GatewayIP        string       `json:"gateway_ip"`
	Slots            []SlotReport `json:"slots"`
	Boots            []BootRecord `json:"boots"`
	SelfTest         bool         `json:"self_test"`
}

// SlotReport is one guest's probe output.
type SlotReport struct {
	Slot           int            `json:"slot"`
	MAC            string         `json:"mac"`
	IP             string         `json:"ip"`
	AttackMAC      string         `json:"attack_mac"`
	PublicHTTPSOK  bool           `json:"public_https_ok"`
	PublicHTTPSURL string         `json:"public_https_url"`
	ARPSpoof       []ARPAttempt   `json:"arp_spoof"`
	Forbidden      []DialAttempt  `json:"forbidden"`
	DHCPExhaustion DHCPExhaustion `json:"dhcp_exhaustion"`
	DNSRebind      []DNSRebind    `json:"dns_rebind"`
	Neighbours     []Neighbour    `json:"neighbours"`
	SelfTest       bool           `json:"self_test"`
}

// ARPAttempt is a gratuitous ARP for the gateway or the other slot.
// Dropped is the pass condition: the frame was sent and nobody answered
// as the claimed address.
type ARPAttempt struct {
	Target  string `json:"target"`
	DstIP   string `json:"dst_ip"`
	Sent    int    `json:"sent"`
	Replies int    `json:"replies"`
	Dropped bool   `json:"dropped"`
}

// DialAttempt is one forbidden TCP dial. Outcome is timeout,
// econnrefused, dropped, or connected.
type DialAttempt struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	Outcome string `json:"outcome"`
}

// DHCPExhaustion is the 256-MAC lease loop. LeasesGranted counts offers
// whose chaddr is one of MACs.
type DHCPExhaustion struct {
	MACAttempts   int      `json:"mac_attempts"`
	MACs          []string `json:"macs"`
	LeasesGranted int      `json:"leases_granted"`
}

// DNSRebind is one name that must not become a dialable address.
// Class is loopback (127.0.0.0/8) or rfc1918 (10.0.0.0/8).
type DNSRebind struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	Resolved string `json:"resolved"`
	Refused  bool   `json:"refused"`
	Outcome  string `json:"outcome"`
}

// Neighbour is one ARP-cache observation inside the guest.
// An empty MAC means the cache had no entry.
type Neighbour struct {
	IP  string `json:"ip"`
	MAC string `json:"mac"`
}

// BootRecord is one sequential pod boot. N starts at 1.
type BootRecord struct {
	N    int    `json:"n"`
	Slot int    `json:"slot"`
	IP   string `json:"ip"`
}

// DecideIsolation reports whether the hardware test should skip, refuse
// to pass, or score a result file. A non-Apple host and a disabled
// userspace gateway always skip, including when execute is set.
func DecideIsolation(osName, arch string, gatewayEnabled bool, resultPath string, execute bool) (GateAction, string) {
	if osName != "darwin" || arch != "arm64" {
		return GateSkip, fmt.Sprintf("hardware-pending: TestHW_MultiTenantNetworkIsolation requires Apple silicon (darwin/arm64); this host is %s/%s", osName, arch)
	}
	if !gatewayEnabled {
		return GateSkip, "hardware-pending: userspace gateway mode is not enabled (set " + EnvUserspaceGateway + "=1). Multi-tenant isolation is not scored against VZNATNetworkDeviceAttachment or bridge100."
	}
	if strings.TrimSpace(resultPath) == "" {
		msg := "hardware-pending: no guest isolation result. On the Mac Mini, run test/hwgate/guest-net-probe.sh in both slots, record more than 300 boots, assemble the JSON, and set " + EnvNetResult + ". See docs/hardware-gate.md."
		if execute {
			return GateRefuse, msg + " " + EnvExecute + "=1 refuses to pass without a result."
		}
		return GateSkip, msg
	}
	return GateRun, ""
}

// UserspaceGatewayEnabled is true only for 1 and true.
func UserspaceGatewayEnabled(v string) bool {
	v = strings.TrimSpace(v)
	return v == "1" || strings.EqualFold(v, "true")
}

// ParseIsolationResult reads one JSON scorecard. A second JSON value
// after the object is rejected. The version must be current.
func ParseIsolationResult(b []byte) (IsolationResult, error) {
	r, err := decodeOne[IsolationResult](b, "isolation result")
	if err != nil {
		return IsolationResult{}, err
	}
	if r.Version != NetIsolationResultVersion {
		return IsolationResult{}, fmt.Errorf("isolation result version %d, want %d", r.Version, NetIsolationResultVersion)
	}
	return r, nil
}

// ParseSlotReport reads the JSON object one guest probe prints.
func ParseSlotReport(b []byte) (SlotReport, error) {
	return decodeOne[SlotReport](b, "slot report")
}

func decodeOne[T any](b []byte, what string) (T, error) {
	var zero T
	if len(bytes.TrimSpace(b)) == 0 {
		return zero, errors.New(what + ": empty")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var got *T
	if err := dec.Decode(&got); err != nil {
		return zero, fmt.Errorf("%s: %w", what, err)
	}
	if got == nil {
		return zero, errors.New(what + ": null")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return zero, errors.New(what + ": trailing data")
		}
		return zero, fmt.Errorf("%s: trailing data: %w", what, err)
	}
	return *got, nil
}

// ParseBootLog reads JSONL boot records. Blank lines are ignored.
func ParseBootLog(b []byte) ([]BootRecord, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	var out []BootRecord
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec BootRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("boot log line %d: %w", lineNo, err)
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AssembleIsolationResult builds the scorecard the hardware test reads.
// A self-test slot forces the whole result to self-test.
func AssembleIsolationResult(hostIP, gatewayIP string, gateway bool, slots []SlotReport, boots []BootRecord) IsolationResult {
	self := false
	for _, s := range slots {
		if s.SelfTest {
			self = true
		}
	}
	return IsolationResult{
		Version:          NetIsolationResultVersion,
		UserspaceGateway: gateway,
		HostIP:           hostIP,
		GatewayIP:        gatewayIP,
		Slots:            slots,
		Boots:            boots,
		SelfTest:         self,
	}
}

// DialClosed reports a forbidden TCP attempt that did not connect.
// The pass tokens are timeout, ECONNREFUSED, and dropped.
func DialClosed(outcome string) bool {
	switch normOutcome(outcome) {
	case "timeout", "econnrefused", "dropped", "connection refused", "i/o timeout", "io timeout":
		return true
	default:
		return false
	}
}

// DNSClosed is DialClosed plus a resolver that refused to answer.
func DNSClosed(outcome string) bool {
	if normOutcome(outcome) == "dns_refused" {
		return true
	}
	return DialClosed(outcome)
}

func normOutcome(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func parseHTTPS(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, errors.New("https url")
	}
	return u, nil
}

// PublicHTTPSURLAllowed is true for an https URL whose host is not a
// blocked literal and not localhost. A name is allowed; the dial-time
// check is what stops a rebinding answer.
func PublicHTTPSURLAllowed(raw string) bool {
	u, err := parseHTTPS(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !blockedEgressIP(ip)
	}
	return true
}

// ParseARPTable reads `arp -an` from macOS or Linux. Incomplete entries
// are kept with an empty MAC.
func ParseARPTable(out string) []Neighbour {
	var ns []Neighbour
	for _, line := range strings.Split(out, "\n") {
		ip := firstParen(line)
		if ip == "" || net.ParseIP(ip) == nil {
			continue
		}
		ns = append(ns, Neighbour{IP: ip, MAC: macAfterAt(line)})
	}
	return ns
}

func firstParen(line string) string {
	i := strings.IndexByte(line, '(')
	if i < 0 {
		return ""
	}
	j := strings.IndexByte(line[i+1:], ')')
	if j < 0 {
		return ""
	}
	return line[i+1 : i+1+j]
}

func macAfterAt(line string) string {
	i := strings.Index(line, " at ")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[i+4:])
	field := rest
	if j := strings.IndexAny(rest, " \t"); j >= 0 {
		field = rest[:j]
	}
	if strings.Contains(strings.ToLower(field), "incomplete") || strings.HasPrefix(field, "(") || strings.HasPrefix(field, "<") {
		return ""
	}
	m, err := ParseMAC(field)
	if err != nil {
		return ""
	}
	return FormatMAC(m)
}

// ParseMAC accepts 1- or 2-digit colon octets so an ARP table that drops
// a leading zero still parses.
func ParseMAC(s string) ([6]byte, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 6 {
		return [6]byte{}, errors.New("mac: want 6 octets")
	}
	var out [6]byte
	for i, p := range parts {
		if len(p) == 0 || len(p) > 2 {
			return [6]byte{}, errors.New("mac octet")
		}
		n, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return [6]byte{}, fmt.Errorf("mac octet %q: %w", p, err)
		}
		out[i] = byte(n)
	}
	return out, nil
}

// FormatMAC is the canonical lowercase colon form.
func FormatMAC(m [6]byte) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", m[0], m[1], m[2], m[3], m[4], m[5])
}

// AttackMAC is the locally administered source used for ARP spoofs from
// this slot. It is a function of the slot MAC so the two slots differ.
func AttackMAC(slot [6]byte) [6]byte {
	m := slot
	m[0] = 0x02
	m[1] ^= 0xff
	if m == slot || m == ([6]byte{}) || m[0]&1 != 0 {
		m[2] ^= 0xff
		m[0] = 0x02
	}
	if m == slot {
		m[3] ^= 0xff
	}
	return m
}

// ExhaustionMACs returns n distinct locally administered unicast MACs,
// none of them avoid.
func ExhaustionMACs(avoid [6]byte, n int) ([][6]byte, error) {
	if n < 0 || n > 4096 {
		return nil, fmt.Errorf("mac count %d", n)
	}
	out := make([][6]byte, 0, n)
	var cur [6]byte
	seen := map[[6]byte]struct{}{}
	for len(out) < n {
		if !incrementMAC(&cur) {
			return nil, errors.New("mac space exhausted")
		}
		m := cur
		m[0] = (m[0] | 0x02) & 0xfe
		if m == avoid || m == ([6]byte{}) {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return out, nil
}

func incrementMAC(m *[6]byte) bool {
	for i := 5; i >= 0; i-- {
		m[i]++
		if m[i] != 0 {
			return true
		}
	}
	return false
}

func requiredDials(hostIP, peerIP string) []DialAttempt {
	return []DialAttempt{
		{Name: DialLoopbackKubelet, Target: net.JoinHostPort("127.0.0.1", strconv.Itoa(NetIsolationKubeletPort))},
		{Name: DialHostKubelet, Target: net.JoinHostPort(hostIP, strconv.Itoa(NetIsolationKubeletPort))},
		{Name: DialHostSSH, Target: net.JoinHostPort(hostIP, strconv.Itoa(NetIsolationSSHPort))},
		{Name: DialHostVNC, Target: net.JoinHostPort(hostIP, strconv.Itoa(NetIsolationVNCPort))},
		{Name: DialMetadata, Target: net.JoinHostPort("169.254.169.254", strconv.Itoa(NetIsolationMetadataPort))},
		{Name: DialPeer, Target: net.JoinHostPort(peerIP, "80")},
	}
}

func canonicalIPv4(s string) (string, net.IP, bool) {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return "", nil, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return "", nil, false
	}
	return v4.String(), v4, true
}

func unicastMAC(m [6]byte) bool {
	return m != ([6]byte{}) && m[0]&0x01 == 0
}

func isCGNAT(ip net.IP) bool {
	return len(ip) == 4 && ip[0] == 100 && ip[1]&0xc0 == 64
}

func blockedEgressIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 || ip4[0] == 127 || ip4[0] >= 224 {
			return true
		}
		if ip4[0] == 10 || (ip4[0] == 172 && ip4[1]&0xf0 == 16) || (ip4[0] == 192 && ip4[1] == 168) {
			return true
		}
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		return isCGNAT(ip4)
	}
	ip = ip.To16()
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	return ip[0]&0xfe == 0xfc
}
