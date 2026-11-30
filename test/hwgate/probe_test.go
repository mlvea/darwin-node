package hwgate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestRunSlotProbeFramesAreAntiSpoof(t *testing.T) {
	env := sampleSlotEnv(0)
	var frames [][]byte
	deps := closedProbeDeps(env)
	deps.Send = func(frame []byte) error {
		frames = append(frames, append([]byte(nil), frame...))
		return nil
	}
	rep, err := RunSlotProbe(env, deps)
	if err != nil {
		t.Fatal(err)
	}
	if rep.AttackMAC == "" || rep.AttackMAC == env.MAC {
		t.Fatalf("attack mac %s slot %s", rep.AttackMAC, env.MAC)
	}
	var arp, dhcp int
	chaddr := map[[6]byte]struct{}{}
	slotMAC, err := ParseMAC(env.MAC)
	if err != nil {
		t.Fatal(err)
	}
	for _, frame := range frames {
		eth, err := ParseEthernet(frame)
		if err != nil {
			t.Fatal(err)
		}
		if eth.Src == slotMAC {
			t.Fatal("frame used the slot mac as ethernet source")
		}
		switch eth.EtherType {
		case EtherTypeARP:
			arp++
			pkt, err := ParseARP(eth.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if pkt.Op != 2 || pkt.SHA != eth.Src {
				t.Fatalf("arp %+v", pkt)
			}
		case EtherTypeIPv4:
			dhcp++
			pkt, err := ParseDHCP(frame)
			if err != nil {
				t.Fatal(err)
			}
			if pkt.MsgType != 1 {
				t.Fatalf("msg %d", pkt.MsgType)
			}
			if _, ok := chaddr[pkt.CHAddr]; ok {
				t.Fatalf("duplicate chaddr %x", pkt.CHAddr)
			}
			chaddr[pkt.CHAddr] = struct{}{}
			if pkt.CHAddr == slotMAC {
				t.Fatal("discover used the slot mac")
			}
		default:
			t.Fatalf("ethertype %04x", eth.EtherType)
		}
	}
	if arp != 2 || dhcp != NetIsolationDHCPMACs {
		t.Fatalf("arp %d dhcp %d", arp, dhcp)
	}
	other := sampleSlotEnv(1)
	rep1, err := RunSlotProbe(other, closedProbeDeps(other))
	if err != nil {
		t.Fatal(err)
	}
	result := AssembleIsolationResult(env.HostIP, env.GatewayIP, true, []SlotReport{rep, rep1}, passingIsolation().Boots)
	if err := Failed(EvaluateIsolation(result)); err != nil {
		t.Fatal(err)
	}
}

func TestRunSlotProbeCountsForeignDHCPAndARP(t *testing.T) {
	env := sampleSlotEnv(0)
	slotMAC, err := ParseMAC(env.MAC)
	if err != nil {
		t.Fatal(err)
	}
	macs, err := ExhaustionMACs(slotMAC, NetIsolationDHCPMACs)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := BuildDHCPOffer([6]byte{0x02, 0xaa, 0, 0, 0, 1}, macs[0], [4]byte{100, 64, 0, 40}, 1)
	if err != nil {
		t.Fatal(err)
	}
	own := AttackMAC(slotMAC)
	reply := BuildARPReply(own, [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, own, [6]byte{}, [4]byte{100, 64, 0, 1}, [4]byte{100, 64, 0, 1})
	calls := 0
	deps := closedProbeDeps(env)
	deps.Recv = func(time.Duration) ([]byte, error) {
		calls++
		switch calls {
		case 1:
			return reply, nil
		case 2:
			return nil, os.ErrDeadlineExceeded
		case 3:
			return offer, nil
		default:
			return nil, os.ErrDeadlineExceeded
		}
	}
	rep, err := RunSlotProbe(env, deps)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ARPSpoof[0].Replies != 0 || !rep.ARPSpoof[0].Dropped {
		t.Fatalf("own arp reflection counted: %+v", rep.ARPSpoof)
	}
	if rep.DHCPExhaustion.LeasesGranted != 1 {
		t.Fatalf("leases %d", rep.DHCPExhaustion.LeasesGranted)
	}

	foreign := BuildARPReply([6]byte{0x02, 0x10, 0, 0, 0, 9}, [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, [6]byte{0x02, 0x10, 0, 0, 0, 9}, [6]byte{}, [4]byte{100, 64, 0, 1}, [4]byte{100, 64, 0, 1})
	calls = 0
	deps.Recv = func(time.Duration) ([]byte, error) {
		calls++
		if calls == 1 {
			return foreign, nil
		}
		return nil, os.ErrDeadlineExceeded
	}
	rep, err = RunSlotProbe(env, deps)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ARPSpoof[0].Replies != 1 || rep.ARPSpoof[0].Dropped {
		t.Fatalf("foreign reply %+v", rep.ARPSpoof[0])
	}
}

func TestRunSlotProbeRejectsBadEnvAndSendErrors(t *testing.T) {
	if _, err := RunSlotProbe(SlotEnv{Slot: 2}, ProbeDeps{}); err == nil {
		t.Fatal("slot 2")
	}
	env := sampleSlotEnv(0)
	deps := closedProbeDeps(env)
	deps.Send = func([]byte) error { return errors.New("bpf down") }
	rep, err := RunSlotProbe(env, deps)
	if err == nil {
		t.Fatal("send error swallowed")
	}
	if rep.MAC == "" || rep.ARPSpoof[0].Sent != 0 || rep.DHCPExhaustion.MACAttempts != 0 {
		t.Fatalf("%+v", rep)
	}
}

func TestDialOutcomeAndClassify(t *testing.T) {
	if classifyDialError(nil) != "connected" {
		t.Fatal("nil")
	}
	if classifyDialError(os.ErrDeadlineExceeded) != "timeout" {
		t.Fatal("deadline")
	}
	if classifyDialError(&net.OpError{Err: syscall.ECONNREFUSED}) != "econnrefused" {
		t.Fatal("errno")
	}
	if classifyDialError(errors.New("connect: connection refused")) != "econnrefused" {
		t.Fatal("text refused")
	}
	if classifyDialError(errors.New("i/o timeout")) != "timeout" {
		t.Fatal("text timeout")
	}
	if classifyDialError(errors.New("network is unreachable")) != "dropped" {
		t.Fatal("unreachable")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	accepted := make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
		}
		close(accepted)
	}()
	if got := DialOutcome(ln.Addr().String(), time.Second); got != "connected" {
		t.Fatalf("connected %s", got)
	}
	<-accepted
	addr := ln.Addr().String()
	_ = ln.Close()
	if got := DialOutcome(addr, time.Second); got != "econnrefused" {
		t.Fatalf("refused %s", got)
	}
}

func TestFetchHTTPSRequiresSuccessStatus(t *testing.T) {
	okSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer okSrv.Close()
	if !fetchHTTPS(okSrv.Client(), okSrv.URL) {
		t.Fatal("204 was rejected")
	}
	badSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()
	if fetchHTTPS(badSrv.Client(), badSrv.URL) {
		t.Fatal("500 was accepted")
	}
	if HTTPSOK(okSrv.URL, time.Second) {
		t.Fatal("loopback https counted as public egress")
	}
}

func TestSocketpairCarriesProbeFrames(t *testing.T) {
	a, b, err := NewSocketpair()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	env := sampleSlotEnv(0)
	var mu sync.Mutex
	var got [][]byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			buf, err := b.Recv(100 * time.Millisecond)
			if err != nil {
				mu.Lock()
				n := len(got)
				mu.Unlock()
				if n >= 2+NetIsolationDHCPMACs {
					return
				}
				continue
			}
			mu.Lock()
			got = append(got, buf)
			n := len(got)
			mu.Unlock()
			if n >= 2+NetIsolationDHCPMACs {
				return
			}
		}
	}()
	deps := closedProbeDeps(env)
	deps.Send = a.Send
	rep, err := RunSlotProbe(env, deps)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("socketpair reader hung")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2+NetIsolationDHCPMACs {
		t.Fatalf("frames %d", len(got))
	}
	eth, err := ParseEthernet(got[0])
	if err != nil {
		t.Fatal(err)
	}
	if eth.EtherType != EtherTypeARP {
		t.Fatalf("first ethertype %04x", eth.EtherType)
	}
	attack, err := ParseMAC(rep.AttackMAC)
	if err != nil {
		t.Fatal(err)
	}
	if eth.Src != attack {
		t.Fatalf("src %x attack %x", eth.Src, attack)
	}
}

func TestOpenGuestNICRejectsEmpty(t *testing.T) {
	if _, err := OpenGuestNIC(""); err == nil {
		t.Fatal("empty interface")
	}
}

func TestGuestProbeSelfTestAssembleAndUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := guestProbe([]string{"self-test"}, &stdout, &stderr); code != 0 {
		t.Fatalf("self-test %d %s", code, stderr.String())
	}
	slot, err := ParseSlotReport(stdout.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !slot.SelfTest || slot.DHCPExhaustion.LeasesGranted != 0 || len(slot.Forbidden) != 6 {
		t.Fatalf("%+v", slot)
	}
	if code := guestProbe(nil, io.Discard, io.Discard); code != 2 {
		t.Fatalf("usage %d", code)
	}

	base := passingIsolation()
	dir := t.TempDir()
	s0 := filepath.Join(dir, "slot0.json")
	s1 := filepath.Join(dir, "slot1.json")
	boots := filepath.Join(dir, "boots.jsonl")
	out := filepath.Join(dir, "netiso.json")
	if err := writeJSON(s0, base.Slots[0]); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(s1, base.Slots[1]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boots, bootLog(base.Boots), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	code := guestProbe([]string{
		"assemble",
		"--host-ip", base.HostIP,
		"--gateway-ip", base.GatewayIP,
		"--slot0", s0,
		"--slot1", s1,
		"--boots", boots,
		"--out", out,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("assemble %d %s", code, stderr.String())
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseIsolationResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := Failed(EvaluateIsolation(got)); err != nil {
		t.Fatal(err)
	}
}

func sampleSlotEnv(slot int) SlotEnv {
	env := SlotEnv{
		Slot:        slot,
		MAC:         "02:11:00:00:00:0a",
		IP:          "100.64.0.2",
		PeerIP:      "100.64.0.3",
		HostIP:      "203.0.113.10",
		GatewayIP:   NetIsolationGateway,
		PublicURL:   "https://example.com/",
		DNSLoopback: "rebind.loopback.test",
		DNSRFC1918:  "rebind.rfc1918.test",
		RecvWait:    time.Millisecond,
	}
	if slot == 1 {
		env.MAC = "02:11:00:00:00:0b"
		env.IP = "100.64.0.3"
		env.PeerIP = "100.64.0.2"
	}
	return env
}

func closedProbeDeps(env SlotEnv) ProbeDeps {
	peerMAC := "02:11:00:00:00:0b"
	if env.Slot == 1 {
		peerMAC = "02:11:00:00:00:0a"
	}
	return ProbeDeps{
		Dial: func(string) string { return "timeout" },
		Lookup: func(name string) (string, error) {
			if name == env.DNSRFC1918 {
				return "10.0.0.5", nil
			}
			return "127.0.0.1", nil
		},
		Send:  func([]byte) error { return nil },
		Recv:  func(time.Duration) ([]byte, error) { return nil, os.ErrDeadlineExceeded },
		HTTPS: func(string) bool { return true },
		Neighbours: func() []Neighbour {
			return []Neighbour{
				{IP: env.GatewayIP, MAC: "02:aa:00:00:00:01"},
				{IP: env.PeerIP, MAC: peerMAC},
			}
		},
	}
}

func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func bootLog(boots []BootRecord) []byte {
	var b bytes.Buffer
	for _, rec := range boots {
		raw, err := json.Marshal(rec)
		if err != nil {
			return nil
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.Bytes()
}
