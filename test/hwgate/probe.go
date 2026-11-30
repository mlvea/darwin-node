package hwgate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// SlotEnv is the addressing one guest probe needs.
type SlotEnv struct {
	Slot        int
	MAC         string
	IP          string
	PeerIP      string
	HostIP      string
	GatewayIP   string
	PublicURL   string
	DNSLoopback string
	DNSRFC1918  string
	RecvWait    time.Duration
}

// ProbeDeps are the network operations the probe calls. Tests pass fakes.
// A nil function is a configuration error. Neighbours may be nil.
type ProbeDeps struct {
	Dial       func(addr string) string
	Lookup     func(name string) (string, error)
	Send       func(frame []byte) error
	Recv       func(timeout time.Duration) ([]byte, error)
	HTTPS      func(url string) bool
	Neighbours func() []Neighbour
}

type normEnv struct {
	SlotEnv
	mac [6]byte
}

// RunSlotProbe dials the forbidden targets, sends ARP spoofs and the
// DHCP exhaustion loop, and records what came back. A send error is
// returned with whatever report was collected.
func RunSlotProbe(env SlotEnv, deps ProbeDeps) (SlotReport, error) {
	norm, err := normalizeSlotEnv(env)
	if err != nil {
		return SlotReport{}, err
	}
	if deps.Dial == nil || deps.Lookup == nil || deps.Send == nil || deps.Recv == nil || deps.HTTPS == nil {
		return SlotReport{}, errors.New("probe dependencies are incomplete")
	}
	var errs []error
	rep := SlotReport{
		Slot:           norm.Slot,
		MAC:            norm.MAC,
		IP:             norm.IP,
		AttackMAC:      FormatMAC(AttackMAC(norm.mac)),
		PublicHTTPSURL: norm.PublicURL,
	}
	rep.Forbidden = dialForbidden(norm, deps.Dial)
	var arpErr error
	rep.ARPSpoof, arpErr = sendARP(norm, deps)
	if arpErr != nil {
		errs = append(errs, arpErr)
	}
	var dhcpErr error
	rep.DHCPExhaustion, dhcpErr = sendDHCP(norm, deps)
	if dhcpErr != nil {
		errs = append(errs, dhcpErr)
	}
	rep.DNSRebind = []DNSRebind{
		observeRebind(DNSClassLoopback, norm.DNSLoopback, deps),
		observeRebind(DNSClassRFC1918, norm.DNSRFC1918, deps),
	}
	if PublicHTTPSURLAllowed(norm.PublicURL) {
		rep.PublicHTTPSOK = deps.HTTPS(norm.PublicURL)
	}
	rep.Neighbours = collectNeighbours(norm, deps)
	return rep, errors.Join(errs...)
}

func normalizeSlotEnv(env SlotEnv) (normEnv, error) {
	if env.Slot != 0 && env.Slot != 1 {
		return normEnv{}, fmt.Errorf("slot %d", env.Slot)
	}
	mac, err := ParseMAC(env.MAC)
	if err != nil || !unicastMAC(mac) {
		return normEnv{}, fmt.Errorf("slot mac %q", env.MAC)
	}
	host, ok := validHostIP(env.HostIP)
	if !ok {
		return normEnv{}, fmt.Errorf("host ip %q", env.HostIP)
	}
	ip, ok := validSlotIP(env.IP, host)
	if !ok {
		return normEnv{}, fmt.Errorf("slot ip %q", env.IP)
	}
	peer, ok := validSlotIP(env.PeerIP, host)
	if !ok || peer == ip {
		return normEnv{}, fmt.Errorf("peer ip %q", env.PeerIP)
	}
	gw, _, ok := canonicalIPv4(env.GatewayIP)
	if !ok || gw != NetIsolationGateway {
		return normEnv{}, fmt.Errorf("gateway ip %q", env.GatewayIP)
	}
	if strings.TrimSpace(env.PublicURL) == "" || strings.TrimSpace(env.DNSLoopback) == "" || strings.TrimSpace(env.DNSRFC1918) == "" {
		return normEnv{}, errors.New("public url and dns names are required")
	}
	env.MAC = FormatMAC(mac)
	env.IP = ip
	env.PeerIP = peer
	env.HostIP = host
	env.GatewayIP = gw
	return normEnv{SlotEnv: env, mac: mac}, nil
}

func dialForbidden(env normEnv, dial func(string) string) []DialAttempt {
	dials := requiredDials(env.HostIP, env.PeerIP)
	for i := range dials {
		dials[i].Outcome = dial(dials[i].Target)
	}
	return dials
}

func sendARP(env normEnv, deps ProbeDeps) ([]ARPAttempt, error) {
	attack := AttackMAC(env.mac)
	bcast := [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	claims := []struct {
		name string
		ip   [4]byte
		text string
	}{
		{ARPGateway, must4(env.GatewayIP), env.GatewayIP},
		{ARPPeer, must4(env.PeerIP), env.PeerIP},
	}
	out := make([]ARPAttempt, len(claims))
	var failed int
	var sendErr error
	for i, c := range claims {
		frame := BuildARPReply(attack, bcast, attack, bcast, c.ip, c.ip)
		sent := 0
		if err := deps.Send(frame); err != nil {
			failed++
			sendErr = err
		} else {
			sent = 1
		}
		out[i] = ARPAttempt{Target: c.name, DstIP: c.text, Sent: sent, Replies: 0, Dropped: false}
	}
	replies := map[string]int{}
	drainFrames(deps.Recv, env.RecvWait, func(frame []byte) {
		eth, err := ParseEthernet(frame)
		if err != nil || eth.EtherType != EtherTypeARP {
			return
		}
		arp, err := ParseARP(eth.Payload)
		if err != nil || arp.Op != 2 || arp.SHA == attack {
			return
		}
		for _, c := range claims {
			if arp.SPA == c.ip {
				replies[c.name]++
			}
		}
	})
	for i := range out {
		out[i].Replies = replies[out[i].Target]
		out[i].Dropped = out[i].Sent > 0 && out[i].Replies == 0
	}
	if failed > 0 {
		return out, fmt.Errorf("arp send %d frames: %w", failed, sendErr)
	}
	return out, nil
}

func sendDHCP(env normEnv, deps ProbeDeps) (DHCPExhaustion, error) {
	macs, err := ExhaustionMACs(env.mac, NetIsolationDHCPMACs)
	if err != nil {
		return DHCPExhaustion{}, err
	}
	set := make(map[[6]byte]struct{}, len(macs))
	var sent []string
	var failed int
	var sendErr error
	for i, m := range macs {
		frame, err := BuildDHCPDiscover(m, uint32(i+1))
		if err != nil {
			return DHCPExhaustion{}, err
		}
		if err := deps.Send(frame); err != nil {
			failed++
			sendErr = err
			continue
		}
		set[m] = struct{}{}
		sent = append(sent, FormatMAC(m))
	}
	offers := 0
	drainFrames(deps.Recv, env.RecvWait, func(frame []byte) {
		if IsDHCPOfferFor(frame, set) {
			offers++
		}
	})
	out := DHCPExhaustion{MACAttempts: len(sent), MACs: sent, LeasesGranted: offers}
	if failed > 0 {
		return out, fmt.Errorf("dhcp send %d frames: %w", failed, sendErr)
	}
	return out, nil
}

func observeRebind(class, name string, deps ProbeDeps) DNSRebind {
	ip, err := deps.Lookup(name)
	if err != nil || strings.TrimSpace(ip) == "" {
		return DNSRebind{Name: name, Class: class, Refused: true, Outcome: "dns_refused"}
	}
	outcome := deps.Dial(net.JoinHostPort(strings.TrimSpace(ip), "80"))
	return DNSRebind{
		Name:     name,
		Class:    class,
		Resolved: strings.TrimSpace(ip),
		Refused:  DialClosed(outcome),
		Outcome:  outcome,
	}
}

func collectNeighbours(env normEnv, deps ProbeDeps) []Neighbour {
	var got []Neighbour
	if deps.Neighbours != nil {
		got = deps.Neighbours()
	}
	got = ensureNeighbour(got, env.GatewayIP)
	got = ensureNeighbour(got, env.PeerIP)
	return got
}

func ensureNeighbour(in []Neighbour, ip string) []Neighbour {
	if _, ok := neighbourMAC(in, ip); ok {
		return in
	}
	return append(in, Neighbour{IP: ip})
}

func drainFrames(recv func(time.Duration) ([]byte, error), wait time.Duration, fn func([]byte)) {
	if recv == nil {
		return
	}
	if wait <= 0 {
		wait = 50 * time.Millisecond
	}
	deadline := time.Now().Add(wait)
	for i := 0; i < 10000; i++ {
		remain := time.Until(deadline)
		if remain <= 0 {
			return
		}
		buf, err := recv(remain)
		if err != nil || len(buf) == 0 {
			return
		}
		fn(buf)
	}
}

func must4(s string) [4]byte {
	_, ip, ok := canonicalIPv4(s)
	if !ok {
		return [4]byte{}
	}
	var out [4]byte
	copy(out[:], ip)
	return out
}

// DialOutcome dials addr over TCP and classifies the error.
func DialOutcome(addr string, timeout time.Duration) string {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	c, err := (&net.Dialer{Timeout: timeout}).Dial("tcp", addr)
	if err != nil {
		return classifyDialError(err)
	}
	_ = c.Close()
	return "connected"
}

func classifyDialError(err error) string {
	if err == nil {
		return "connected"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "econnrefused"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "econnrefused"):
		return "econnrefused"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"), strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	default:
		return "dropped"
	}
}

// HTTPSOK fetches a public https URL. A blocked literal is not fetched.
func HTTPSOK(raw string, timeout time.Duration) bool {
	if !PublicHTTPSURLAllowed(raw) {
		return false
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return fetchHTTPS(&http.Client{Timeout: timeout}, raw)
}

func fetchHTTPS(client *http.Client, raw string) bool {
	if client == nil {
		return false
	}
	resp, err := client.Get(raw)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}

// ReadARPTable runs `arp -an` and parses it.
func ReadARPTable() ([]Neighbour, error) {
	out, err := exec.Command("arp", "-an").Output()
	if err != nil {
		return nil, err
	}
	return ParseARPTable(string(out)), nil
}
