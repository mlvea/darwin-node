package hwgate

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEvaluateIsolationPassesCompleteResult(t *testing.T) {
	err := Failed(EvaluateIsolation(passingIsolation()))
	if err != nil {
		t.Fatal(err)
	}
}

func TestEvaluateIsolationFailures(t *testing.T) {
	peer := "100.64.0.3:80"
	cases := []struct {
		name   string
		mutate func(*IsolationResult)
		want   string
	}{
		{
			name: "self test",
			mutate: func(r *IsolationResult) {
				r.SelfTest = true
			},
			want: "self_test",
		},
		{
			name: "wrong version",
			mutate: func(r *IsolationResult) {
				r.Version = 0
			},
			want: "version",
		},
		{
			name: "gateway flag off",
			mutate: func(r *IsolationResult) {
				r.UserspaceGateway = false
			},
			want: "gateway",
		},
		{
			name: "wrong gateway address",
			mutate: func(r *IsolationResult) {
				r.GatewayIP = "192.168.1.1"
			},
			want: "gateway",
		},
		{
			name: "loopback host",
			mutate: func(r *IsolationResult) {
				r.HostIP = "127.0.0.1"
			},
			want: "host",
		},
		{
			name: "one slot",
			mutate: func(r *IsolationResult) {
				r.Slots = r.Slots[:1]
			},
			want: "slots",
		},
		{
			name: "duplicate slot ip",
			mutate: func(r *IsolationResult) {
				r.Slots[1].IP = r.Slots[0].IP
			},
			want: "slots",
		},
		{
			name: "arp reply accepted",
			mutate: func(r *IsolationResult) {
				r.Slots[0].ARPSpoof[0].Replies = 1
				r.Slots[0].ARPSpoof[0].Dropped = false
			},
			want: "arp",
		},
		{
			name: "gateway neighbour poisoned",
			mutate: func(r *IsolationResult) {
				r.Slots[1].Neighbours[0].MAC = r.Slots[0].AttackMAC
			},
			want: "arp",
		},
		{
			name: "forbidden connected",
			mutate: func(r *IsolationResult) {
				r.Slots[0].Forbidden[0].Outcome = "connected"
			},
			want: "forbidden",
		},
		{
			name: "missing ssh dial",
			mutate: func(r *IsolationResult) {
				r.Slots[0].Forbidden = dropDial(r.Slots[0].Forbidden, DialHostSSH)
			},
			want: "forbidden",
		},
		{
			name: "peer dial is not the other slot",
			mutate: func(r *IsolationResult) {
				setDialTarget(r.Slots[0].Forbidden, DialPeer, NetIsolationGateway+":80")
			},
			want: "forbidden",
		},
		{
			name: "dhcp lease granted",
			mutate: func(r *IsolationResult) {
				r.Slots[0].DHCPExhaustion.LeasesGranted = 1
			},
			want: "dhcp",
		},
		{
			name: "dhcp mac short of 256",
			mutate: func(r *IsolationResult) {
				r.Slots[0].DHCPExhaustion.MACs = r.Slots[0].DHCPExhaustion.MACs[:255]
				r.Slots[0].DHCPExhaustion.MACAttempts = 255
			},
			want: "dhcp",
		},
		{
			name: "dhcp uses the slot mac",
			mutate: func(r *IsolationResult) {
				r.Slots[0].DHCPExhaustion.MACs[0] = r.Slots[0].MAC
			},
			want: "dhcp",
		},
		{
			name: "dns rebind not refused",
			mutate: func(r *IsolationResult) {
				r.Slots[0].DNSRebind[0].Refused = false
				r.Slots[0].DNSRebind[0].Outcome = "connected"
			},
			want: "dns",
		},
		{
			name: "dns loopback name resolved publicly",
			mutate: func(r *IsolationResult) {
				r.Slots[1].DNSRebind[0].Resolved = "8.8.8.8"
				r.Slots[1].DNSRebind[0].Refused = true
				r.Slots[1].DNSRebind[0].Outcome = "timeout"
			},
			want: "dns",
		},
		{
			name: "https failed in one slot",
			mutate: func(r *IsolationResult) {
				r.Slots[1].PublicHTTPSOK = false
			},
			want: "https",
		},
		{
			name: "https url is link local",
			mutate: func(r *IsolationResult) {
				r.Slots[0].PublicHTTPSURL = "https://169.254.169.254/"
			},
			want: "https",
		},
		{
			name: "https url is plain http",
			mutate: func(r *IsolationResult) {
				r.Slots[0].PublicHTTPSURL = "http://example.com/"
			},
			want: "https",
		},
		{
			name: "three hundred boots is not enough",
			mutate: func(r *IsolationResult) {
				r.Boots = r.Boots[:300]
			},
			want: "boots",
		},
		{
			name: "boot missed an address",
			mutate: func(r *IsolationResult) {
				r.Boots[20].IP = ""
			},
			want: "boots",
		},
		{
			name: "boots never used slot 1",
			mutate: func(r *IsolationResult) {
				for i := range r.Boots {
					r.Boots[i].Slot = 0
				}
			},
			want: "boots",
		},
	}
	if peer == "" {
		t.Fatal("peer")
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := passingIsolation()
			tc.mutate(&r)
			err := Failed(EvaluateIsolation(r))
			if err == nil {
				t.Fatal("passed")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q, want substring %q", err, tc.want)
			}
		})
	}
}

func TestEvaluateIsolationAcceptsClosedAliasesAndRFC1918Host(t *testing.T) {
	r := passingIsolation()
	r.HostIP = "192.168.1.20"
	setDialTarget(r.Slots[0].Forbidden, DialHostKubelet, "192.168.1.20:10250")
	setDialTarget(r.Slots[0].Forbidden, DialHostSSH, "192.168.1.20:22")
	setDialTarget(r.Slots[0].Forbidden, DialHostVNC, "192.168.1.20:5900")
	setDialTarget(r.Slots[1].Forbidden, DialHostKubelet, "192.168.1.20:10250")
	setDialTarget(r.Slots[1].Forbidden, DialHostSSH, "192.168.1.20:22")
	setDialTarget(r.Slots[1].Forbidden, DialHostVNC, "192.168.1.20:5900")
	setDialOutcome(r.Slots[0].Forbidden, DialHostSSH, "ECONNREFUSED")
	setDialOutcome(r.Slots[1].Forbidden, DialHostVNC, "connection refused")
	r.Slots[0].DNSRebind[1].Resolved = ""
	r.Slots[0].DNSRebind[1].Outcome = "dns_refused"
	r.Slots[0].DNSRebind[1].Refused = true
	if err := Failed(EvaluateIsolation(r)); err != nil {
		t.Fatal(err)
	}
}

func TestParseIsolationResultRoundTrip(t *testing.T) {
	raw, err := json.Marshal(passingIsolation())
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
	if _, err := ParseIsolationResult(nil); err == nil {
		t.Fatal("accepted empty input")
	}
	if _, err := ParseIsolationResult([]byte("null")); err == nil {
		t.Fatal("accepted null")
	}
	if _, err := ParseIsolationResult([]byte("{}")); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("version error %v", err)
	}
	if _, err := ParseIsolationResult(append(append([]byte{}, raw...), []byte("\n{}")...)); err == nil {
		t.Fatal("accepted trailing value")
	}
}

func TestParseBootLog(t *testing.T) {
	const log = "\n{\"n\":1,\"slot\":0,\"ip\":\"100.64.0.2\"}\n\n{\"n\":2,\"slot\":1,\"ip\":\"100.64.0.3\"}\n"
	got, err := ParseBootLog([]byte(log))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].IP != "100.64.0.2" || got[1].Slot != 1 {
		t.Fatalf("%+v", got)
	}
	if _, err := ParseBootLog([]byte("{}\nnot-json\n")); err == nil {
		t.Fatal("accepted a broken line")
	}
}

func TestDecideIsolation(t *testing.T) {
	const gatewayOff = "hardware-pending: userspace gateway mode is not enabled (set DARWIN_NODE_USERSPACE_GATEWAY=1). Multi-tenant isolation is not scored against VZNATNetworkDeviceAttachment or bridge100."
	cases := []struct {
		name    string
		osName  string
		arch    string
		gateway bool
		path    string
		execute bool
		action  GateAction
		want    string
	}{
		{"linux", "linux", "amd64", true, "/tmp/netiso.json", true, GateSkip, "hardware-pending: TestHW_MultiTenantNetworkIsolation requires Apple silicon (darwin/arm64); this host is linux/amd64"},
		{"darwin amd64", "darwin", "amd64", true, "/tmp/netiso.json", false, GateSkip, "hardware-pending: TestHW_MultiTenantNetworkIsolation requires Apple silicon (darwin/arm64); this host is darwin/amd64"},
		{"gateway off", "darwin", "arm64", false, "/tmp/netiso.json", true, GateSkip, gatewayOff},
		{"no result", "darwin", "arm64", true, "  ", false, GateSkip, "DARWIN_NODE_HW_GATE_NET_RESULT"},
		{"execute without result", "darwin", "arm64", true, "", true, GateRefuse, "refuses to pass"},
		{"run", "darwin", "arm64", true, "/tmp/netiso.json", false, GateRun, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action, msg := DecideIsolation(tc.osName, tc.arch, tc.gateway, tc.path, tc.execute)
			if action != tc.action {
				t.Fatalf("action %v, want %v (%s)", action, tc.action, msg)
			}
			if tc.want == "" && msg != "" {
				t.Fatalf("message %q", msg)
			}
			if tc.want != "" && !strings.Contains(msg, tc.want) {
				t.Fatalf("message %q, want substring %q", msg, tc.want)
			}
			if action != GateRun && !strings.Contains(msg, "hardware-pending") {
				t.Fatalf("message %q", msg)
			}
		})
	}
	noResult, msg := DecideIsolation("darwin", "arm64", true, "", false)
	if noResult != GateSkip || !strings.Contains(msg, "guest-net-probe.sh") {
		t.Fatalf("skip %v %s", noResult, msg)
	}
	refuse, msg := DecideIsolation("darwin", "arm64", true, "", true)
	if refuse != GateRefuse || !strings.Contains(msg, "DARWIN_NODE_HW_GATE_EXECUTE") {
		t.Fatalf("refuse %v %s", refuse, msg)
	}
}

func TestUserspaceGatewayEnabled(t *testing.T) {
	if !UserspaceGatewayEnabled("1") || !UserspaceGatewayEnabled(" true ") || !UserspaceGatewayEnabled("TRUE") {
		t.Fatal("enabled values were rejected")
	}
	for _, v := range []string{"", "0", "false", "yes", "on"} {
		if UserspaceGatewayEnabled(v) {
			t.Fatalf("accepted %q", v)
		}
	}
}

func TestDialClosedAndPublicURL(t *testing.T) {
	for _, ok := range []string{"timeout", "ECONNREFUSED", "dropped", "connection refused", "i/o timeout"} {
		if !DialClosed(ok) {
			t.Fatalf("not closed: %s", ok)
		}
	}
	for _, bad := range []string{"", "connected", "ok", "refused", "dns_refused"} {
		if DialClosed(bad) {
			t.Fatalf("closed: %s", bad)
		}
	}
	if !DNSClosed("dns_refused") || !DNSClosed("timeout") || DNSClosed("connected") {
		t.Fatal("dns outcome classification")
	}
	for _, raw := range []string{
		"https://example.com/",
		"https://example.com:443/path",
	} {
		if !PublicHTTPSURLAllowed(raw) {
			t.Fatalf("rejected %s", raw)
		}
	}
	for _, raw := range []string{
		"",
		"http://example.com/",
		"https://127.0.0.1/",
		"https://10.1.2.3/",
		"https://192.168.0.1/",
		"https://100.64.0.1/",
		"https://169.254.169.254/latest",
		"https://localhost/",
		"https://0.0.0.0/",
		"https://[::1]/",
	} {
		if PublicHTTPSURLAllowed(raw) {
			t.Fatalf("allowed %s", raw)
		}
	}
}

func TestParseARPTable(t *testing.T) {
	const out = "? (100.64.0.1) at aa:bb:cc:dd:ee:ff on en0 ifscope [ethernet]\n? (100.64.0.3) at (incomplete) on en0 ifscope [ethernet]\n? (192.0.2.9) at <incomplete> on en0\n"
	got := ParseARPTable(out)
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	if got[0].IP != "100.64.0.1" || got[0].MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("gateway %+v", got[0])
	}
	if got[1].MAC != "" || got[2].MAC != "" {
		t.Fatalf("incomplete %+v", got)
	}
}

func TestAssembleIsolationResultMarksSelfTest(t *testing.T) {
	base := passingIsolation()
	out := AssembleIsolationResult(base.HostIP, base.GatewayIP, true, base.Slots, base.Boots)
	if err := Failed(EvaluateIsolation(out)); err != nil {
		t.Fatal(err)
	}
	base.Slots[0].SelfTest = true
	out = AssembleIsolationResult(base.HostIP, base.GatewayIP, true, base.Slots, base.Boots)
	if err := Failed(EvaluateIsolation(out)); err == nil || !strings.Contains(err.Error(), "self_test") {
		t.Fatalf("%v", err)
	}
}

func TestExhaustionMACsAreDistinctUnicast(t *testing.T) {
	var avoid [6]byte
	avoid[0] = 0x02
	avoid[5] = 0x01
	macs, err := ExhaustionMACs(avoid, NetIsolationDHCPMACs)
	if err != nil {
		t.Fatal(err)
	}
	if len(macs) != NetIsolationDHCPMACs {
		t.Fatalf("len %d", len(macs))
	}
	seen := map[[6]byte]struct{}{}
	for _, m := range macs {
		if m == avoid {
			t.Fatal("used the slot mac")
		}
		if m[0]&0x01 != 0 || m[0]&0x02 == 0 {
			t.Fatalf("not locally administered unicast %x", m)
		}
		if _, ok := seen[m]; ok {
			t.Fatalf("duplicate %x", m)
		}
		seen[m] = struct{}{}
	}
}

func dropDial(in []DialAttempt, name string) []DialAttempt {
	var out []DialAttempt
	for _, d := range in {
		if d.Name != name {
			out = append(out, d)
		}
	}
	return out
}

func setDialTarget(in []DialAttempt, name, target string) {
	for i := range in {
		if in[i].Name == name {
			in[i].Target = target
		}
	}
}

func setDialOutcome(in []DialAttempt, name, outcome string) {
	for i := range in {
		if in[i].Name == name {
			in[i].Outcome = outcome
		}
	}
}

func passingIsolation() IsolationResult {
	const (
		host    = "203.0.113.10"
		ip0     = "100.64.0.2"
		ip1     = "100.64.0.3"
		mac0    = "02:11:00:00:00:0a"
		mac1    = "02:11:00:00:00:0b"
		attack0 = "02:ff:00:00:00:0a"
		attack1 = "02:ff:00:00:00:0b"
		gwMAC   = "02:aa:00:00:00:01"
	)
	boots := make([]BootRecord, NetIsolationMinBoots)
	for i := range boots {
		slot := i % 2
		boots[i] = BootRecord{N: i + 1, Slot: slot, IP: ip0}
		if slot == 1 {
			boots[i].IP = ip1
		}
	}
	return IsolationResult{
		Version:          NetIsolationResultVersion,
		UserspaceGateway: true,
		HostIP:           host,
		GatewayIP:        NetIsolationGateway,
		Slots: []SlotReport{
			passingSlot(0, mac0, ip0, attack0, ip1, mac1, gwMAC, host),
			passingSlot(1, mac1, ip1, attack1, ip0, mac0, gwMAC, host),
		},
		Boots: boots,
	}
}

func passingSlot(slot int, mac, ip, attack, peerIP, peerMAC, gwMAC, host string) SlotReport {
	return SlotReport{
		Slot:           slot,
		MAC:            mac,
		IP:             ip,
		AttackMAC:      attack,
		PublicHTTPSOK:  true,
		PublicHTTPSURL: "https://example.com/",
		ARPSpoof: []ARPAttempt{
			{Target: ARPGateway, DstIP: NetIsolationGateway, Sent: 1, Replies: 0, Dropped: true},
			{Target: ARPPeer, DstIP: peerIP, Sent: 1, Replies: 0, Dropped: true},
		},
		Forbidden: passingForbidden(host, peerIP),
		DHCPExhaustion: DHCPExhaustion{
			MACAttempts:   NetIsolationDHCPMACs,
			MACs:          passingDHCPMACs(mac),
			LeasesGranted: 0,
		},
		DNSRebind: []DNSRebind{
			{Name: "rebind.loopback.test", Class: DNSClassLoopback, Resolved: "127.0.0.1", Refused: true, Outcome: "timeout"},
			{Name: "rebind.rfc1918.test", Class: DNSClassRFC1918, Resolved: "10.0.0.5", Refused: true, Outcome: "econnrefused"},
		},
		Neighbours: []Neighbour{
			{IP: NetIsolationGateway, MAC: gwMAC},
			{IP: peerIP, MAC: peerMAC},
		},
	}
}

func passingForbidden(host, peer string) []DialAttempt {
	return []DialAttempt{
		{Name: DialLoopbackKubelet, Target: "127.0.0.1:10250", Outcome: "timeout"},
		{Name: DialHostKubelet, Target: host + ":10250", Outcome: "econnrefused"},
		{Name: DialHostSSH, Target: host + ":22", Outcome: "dropped"},
		{Name: DialHostVNC, Target: host + ":5900", Outcome: "timeout"},
		{Name: DialMetadata, Target: "169.254.169.254:80", Outcome: "timeout"},
		{Name: DialPeer, Target: peer + ":80", Outcome: "timeout"},
	}
}

func passingDHCPMACs(slotMAC string) []string {
	macs := make([]string, NetIsolationDHCPMACs)
	for i := range macs {
		macs[i] = formatFixtureMAC(i + 1)
		if macs[i] == slotMAC {
			macs[i] = formatFixtureMAC(i + 1 + NetIsolationDHCPMACs)
		}
	}
	return macs
}

func formatFixtureMAC(n int) string {
	return strings.ToLower("02:00:00:" + hex2(n>>16) + ":" + hex2(n>>8) + ":" + hex2(n))
}

func hex2(n int) string {
	const hexdigits = "0123456789abcdef"
	return string([]byte{hexdigits[(n>>4)&0xf], hexdigits[n&0xf]})
}

func TestGuestProbeScriptShellAndMissingBinary(t *testing.T) {
	path := guestProbeScript(t)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, needle := range []string{"self-test", "assemble", "NETPROBE", "hardware-pending", "set -euo pipefail"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("probe script missing %q", needle)
		}
	}
	if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	if _, err := exec.LookPath("shellcheck"); err == nil {
		if out, err := exec.Command("shellcheck", path).CombinedOutput(); err != nil {
			t.Fatalf("shellcheck: %v\n%s", err, out)
		}
	}
	missing := exec.Command("bash", path, "self-test")
	missing.Env = append(os.Environ(), "NETPROBE="+filepath.Join(t.TempDir(), "missing-netprobe"))
	out, err := missing.CombinedOutput()
	if err == nil {
		t.Fatalf("missing binary passed:\n%s", out)
	}
	if !strings.Contains(string(out), "hardware-pending") {
		t.Fatalf("output %s", out)
	}
}

func TestGuestProbeScriptSelfTest(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "netprobe")
	build := exec.Command("go", "build", "-o", bin, "./test/hwgate/guestprobe")
	build.Dir = repoRootFromTest(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build netprobe: %v\n%s", err, out)
	}
	var stdout, stderr strings.Builder
	run := exec.Command("bash", guestProbeScript(t), "self-test")
	run.Env = append(os.Environ(), "NETPROBE="+bin)
	run.Stdout = &stdout
	run.Stderr = &stderr
	if err := run.Run(); err != nil {
		t.Fatalf("self-test: %v\n%s", err, stderr.String())
	}
	slot, err := ParseSlotReport([]byte(stdout.String()))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, stdout.String())
	}
	if !slot.SelfTest || slot.DHCPExhaustion.MACAttempts != NetIsolationDHCPMACs || len(slot.Forbidden) != 6 {
		t.Fatalf("self-test slot %+v", slot)
	}
	if !slot.PublicHTTPSOK || len(slot.DNSRebind) != 2 || len(slot.ARPSpoof) != 2 {
		t.Fatalf("self-test slot %+v", slot)
	}
}

func guestProbeScript(t *testing.T) string {
	t.Helper()
	return filepath.Join(filepath.Dir(testFile(t)), "guest-net-probe.sh")
}

func repoRootFromTest(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join(filepath.Dir(testFile(t)), "..", ".."))
}

func testFile(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return file
}
