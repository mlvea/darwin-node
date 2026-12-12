package hostconfig

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFingerprintIgnoresInvariantMapOrder(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	a := baseInput(bin)
	a.Probe = Static{Invariants: map[string]string{"pmset.sleep": "0", "spotlight": "disabled", "sysctl.kern.maxfiles": "122880"}}
	b := baseInput(bin)
	b.Probe = Static{Invariants: map[string]string{"sysctl.kern.maxfiles": "122880", "spotlight": "disabled", "pmset.sleep": "0"}}

	ra := mustFingerprint(t, a)
	rb := mustFingerprint(t, b)
	if ra.Hash == "" || len(ra.Hash) != 64 {
		t.Fatalf("hash %q", ra.Hash)
	}
	if ra.Hash != rb.Hash {
		t.Fatalf("map order changed hash %s vs %s", ra.Hash, rb.Hash)
	}
	if !bytes.Equal(ra.Canonical, rb.Canonical) {
		t.Fatalf("canonical bytes differ:\n%s\n%s", ra.Canonical, rb.Canonical)
	}
	if !bytes.Contains(ra.Canonical, []byte(`"pmset.sleep"`)) || bytes.Contains(ra.Canonical, []byte("\n")) {
		t.Fatalf("canonical JSON is not compact or is missing a key: %s", ra.Canonical)
	}
}

func TestSecretsDoNotAffectOrAppearInHashInput(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	plist := writeFile(t, filepath.Join(dir, "io.darwin-node.node.plist"), []byte(plistBody("mac-a", "10.0.0.8", "s3cret-token")))
	anchor := writeFile(t, filepath.Join(dir, "anchor"), []byte("nat on en0 from 192.168.64.1 to any -> (en0)\n"))

	clean := baseInput(bin)
	clean.Plists = []string{plist}
	clean.PfAnchor = anchor
	clean.Probe = Static{Invariants: map[string]string{
		"pmset.sleep":      "0",
		"hw.uuid":          "should-be-dropped",
		"kern.hostname":    "mac-a",
		"net.inet.ip.addr": "10.9.9.9",
		"spotlight":        "disabled",
	}}

	dirty := clean
	dirty.Agent.NodeName = "mac-mini-serial-host"
	dirty.Agent.ProviderID = "darwin://C02SERIAL99"
	dirty.Agent.Serial = "C02SERIAL99"
	dirty.Agent.PlatformUUID = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	dirty.Agent.IPs = []string{"10.1.2.3", "fd00::1"}
	dirty.Agent.MACs = []string{"aa:bb:cc:dd:ee:ff"}
	dirty.Agent.ListenAddress = "10.1.2.3"
	dirty.Agent.BridgeInterface = "en7"
	dirty.Agent.CacheDir = filepath.Join(dir, "cache-secret")
	dirty.Agent.KubeConfig = "/var/lib/darwin-node/kubeconfig"
	dirty.Agent.CertPEM = "-----BEGIN CERTIFICATE-----\nMIISECRET\n-----END CERTIFICATE-----"
	dirty.Agent.KeyPEM = "-----BEGIN PRIVATE KEY-----\nMIIKEY\n-----END PRIVATE KEY-----"
	dirty.Agent.Tokens = []string{"eyJhbGciOi-super-secret-token"}
	dirty.Agent.PullSecrets = []string{"pull-secret-docker-json"}
	dirty.Agent.CacheContents = "cache-blob-not-hashed"
	dirty.Agent.MetricsAddress = "10.1.2.3:9102"
	dirty.Agent.CertPath = "/var/lib/darwin-node/tls.crt"
	dirty.Agent.KeyPath = "/var/lib/darwin-node/tls.key"
	dirty.Agent.ClientCA = "/var/lib/darwin-node/ca.crt"
	dirty.Agent.SSHPrivateKey = "/Users/mini/.ssh/id_ed25519"
	dirty.Agent.SSHPassword = "hunter2-password"
	dirty.Plists = []string{writeFile(t, filepath.Join(dir, "other", "io.darwin-node.node.plist"), []byte(plistBody("mac-b", "10.9.8.7", "another-token-value")))}
	dirty.PfAnchor = writeFile(t, filepath.Join(dir, "anchor-b"), []byte("nat on en5 from 10.8.8.8 to any -> (en5)\n"))
	dirty.Probe = Static{Invariants: map[string]string{
		"spotlight":      "disabled",
		"pmset.sleep":    "0",
		"IOPlatformUUID": "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
		"serial":         "C02SERIAL99",
	}}

	ra := mustFingerprint(t, clean)
	rb := mustFingerprint(t, dirty)
	if ra.Hash != rb.Hash {
		t.Fatalf("per-host values changed the fingerprint\n clean %s\n dirty %s\n canonical %s", ra.Hash, rb.Hash, rb.Canonical)
	}
	secrets := []string{
		"mac-mini-serial-host", "mac-a", "mac-b", "C02SERIAL99",
		"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
		"10.1.2.3", "10.0.0.8", "10.9.8.7", "10.9.9.9", "10.8.8.8", "fd00::1",
		"aa:bb:cc:dd:ee:ff", "en7", "en0", "en5",
		"s3cret-token", "another-token-value", "eyJhbGciOi-super-secret-token",
		"pull-secret-docker-json", "cache-blob-not-hashed",
		"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY", "MIISECRET", "MIIKEY",
		"hunter2-password", "id_ed25519", "kubeconfig", "tls.crt",
		"should-be-dropped", "IOPlatformUUID",
	}
	in := string(ra.Canonical)
	for _, secret := range secrets {
		if strings.Contains(in, secret) {
			t.Fatalf("hash input contains %q:\n%s", secret, in)
		}
	}
}

func TestDrainGatedOSReadingsStayOutOfTheHash(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	a := baseInput(bin)
	a.Probe = Static{OSBuild: "24E263", OSVersion: "15.4.1", Invariants: map[string]string{"pmset.sleep": "1"}}
	a.AgentVersion = "dev"
	b := baseInput(bin)
	b.Probe = Static{OSBuild: "25A5276g", OSVersion: "26.0", Invariants: map[string]string{"pmset.sleep": "1"}}
	b.AgentVersion = "v1.2.3-githash"

	ra := mustFingerprint(t, a)
	rb := mustFingerprint(t, b)
	if ra.Hash != rb.Hash {
		t.Fatal("os build or agent version changed the fingerprint")
	}
	if bytes.Contains(ra.Canonical, []byte("24E263")) || bytes.Contains(ra.Canonical, []byte("15.4.1")) {
		t.Fatalf("drain-gated os readings are in the hash input: %s", ra.Canonical)
	}
	if ra.OSBuild != "24E263" || ra.OSVersion != "15.4.1" || rb.OSBuild != "25A5276g" {
		t.Fatalf("report lost os readings: %+v %+v", ra, rb)
	}
}

func TestMissingPlistAndAnchorAreAbsent(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	in := baseInput(bin)
	in.Plists = []string{filepath.Join(dir, "missing.plist")}
	in.PfAnchor = filepath.Join(dir, "missing.anchor")
	r := mustFingerprint(t, in)
	if r.Components["launchd_plists_sha256"] == "" || r.Components["pf_anchor_sha256"] != "absent" {
		t.Fatalf("components %+v", r.Components)
	}
	// A second call with the same missing paths is deterministic.
	again := mustFingerprint(t, in)
	if again.Hash != r.Hash {
		t.Fatal("missing files were not deterministic")
	}
}

func TestPlistFleetFlagChangesHashButNodenameDoesNot(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	base := baseInput(bin)
	base.Plists = []string{writeFile(t, filepath.Join(dir, "a", "io.darwin-node.node.plist"), []byte(plistBody("host-a", "127.0.0.1", "tok-a")))}
	moved := baseInput(bin)
	moved.Plists = []string{writeFile(t, filepath.Join(dir, "b", "io.darwin-node.node.plist"), []byte(plistBody("host-b", "10.0.0.9", "tok-b")))}
	if mustFingerprint(t, base).Hash != mustFingerprint(t, moved).Hash {
		t.Fatal("per-host plist fields changed the fingerprint")
	}
	changed := baseInput(bin)
	body := strings.Replace(plistBody("host-a", "127.0.0.1", "tok-a"), "<string>2</string>", "<string>1</string>", 1)
	changed.Plists = []string{writeFile(t, filepath.Join(dir, "c", "io.darwin-node.node.plist"), []byte(body))}
	if mustFingerprint(t, base).Hash == mustFingerprint(t, changed).Hash {
		t.Fatal("max-vms change in the plist did not change the fingerprint")
	}
}

func TestPfInterfaceAndAddressNormalisation(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	one := baseInput(bin)
	one.PfAnchor = writeFile(t, filepath.Join(dir, "a"), []byte("nat on en0 from 192.168.64.0/24 to any -> (en0) # aa:bb:cc:dd:ee:ff\n"))
	two := baseInput(bin)
	two.PfAnchor = writeFile(t, filepath.Join(dir, "b"), []byte("nat on en1 from 10.20.30.0/24 to any -> (en1) # 11:22:33:44:55:66\n"))
	if mustFingerprint(t, one).Hash != mustFingerprint(t, two).Hash {
		t.Fatal("interface, IP, or MAC changed the pf fingerprint")
	}
	three := baseInput(bin)
	three.PfAnchor = writeFile(t, filepath.Join(dir, "c"), []byte("block drop all\n"))
	if mustFingerprint(t, one).Hash == mustFingerprint(t, three).Hash {
		t.Fatal("a different anchor rule did not change the fingerprint")
	}
}

func TestSupervisorDisabledLeavesWireEmpty(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	off := baseInput(bin)
	off.SupervisorEnabled = false
	r := mustFingerprint(t, off)
	if r.Components["supervisor_sha256"] != "" || r.Components["supervisor_wire_major"] != "" || r.WireMajor != "" {
		t.Fatalf("disabled supervisor leaked into components %+v wire %q", r.Components, r.WireMajor)
	}
	on := baseInput(bin)
	on.SupervisorEnabled = true
	on.SupervisorBinary = bin
	on.WireMajor = "1"
	ron := mustFingerprint(t, on)
	if ron.Components["supervisor_sha256"] == "" || ron.Components["supervisor_wire_major"] != "1" || ron.WireMajor != "1" {
		t.Fatalf("enabled supervisor %+v", ron.Components)
	}
	if ron.Hash == r.Hash {
		t.Fatal("enabling the supervisor did not change the fingerprint")
	}
}

func TestGuestProtoAndAgentConfigAffectHash(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	a := baseInput(bin)
	b := baseInput(bin)
	b.Agent.MaxVMs = 1
	if mustFingerprint(t, a).Hash == mustFingerprint(t, b).Hash {
		t.Fatal("slot capacity did not change the fingerprint")
	}
	c := baseInput(bin)
	c.GuestProtoMin, c.GuestProtoMax = 1, 2
	rc := mustFingerprint(t, c)
	if rc.Components["guest_proto_range"] != "1..2" || rc.Hash == mustFingerprint(t, a).Hash {
		t.Fatalf("proto range %+v hash collision", rc.Components)
	}
}

func TestDecideDriftReasons(t *testing.T) {
	applied := Report{
		Hash:   strings.Repeat("ab", 32),
		Prefix: strings.Repeat("ab", 8),
		Components: map[string]string{
			"darwin_node_sha256":    "bin",
			"supervisor_sha256":     "sup",
			"supervisor_wire_major": "1",
			"pf_anchor_sha256":      "pf",
			"launchd_plists_sha256": "plist",
			"host_invariants":       "inv",
			"guest_proto_range":     "1..1",
			"agent_config_sha256":   "cfg",
		},
	}
	cases := []struct {
		name    string
		desired string
		comps   map[string]string
		auto    bool
		ready   bool
		badJSON bool
		status  string
		reason  string
	}{
		{name: "pending", status: "Unknown", reason: "HostConfigPending"},
		{name: "auto update beats a match", desired: applied.Hash, auto: true, ready: true, status: "False", reason: "AutoUpdateEnabled"},
		{name: "auto update beats no desired", auto: true, ready: true, status: "False", reason: "AutoUpdateEnabled"},
		{name: "no desired", ready: true, status: "Unknown", reason: "NoDesiredHash"},
		{name: "match", desired: applied.Hash, ready: true, status: "True", reason: "ConfigMatch"},
		{name: "binary", desired: "nope", ready: true, comps: map[string]string{"darwin_node_sha256": "other", "pf_anchor_sha256": "pf"}, status: "False", reason: "BinaryDrift"},
		{name: "supervisor binary before pf", desired: "nope", ready: true, comps: map[string]string{"supervisor_sha256": "other", "pf_anchor_sha256": "other"}, status: "False", reason: "BinaryDrift"},
		{name: "wire major", desired: "nope", ready: true, comps: map[string]string{"supervisor_wire_major": "2", "launchd_plists_sha256": "other"}, status: "False", reason: "BinaryDrift"},
		{name: "pf", desired: "nope", ready: true, comps: map[string]string{"pf_anchor_sha256": "other", "launchd_plists_sha256": "other"}, status: "False", reason: "PfDrift"},
		{name: "plist", desired: "nope", ready: true, comps: map[string]string{"launchd_plists_sha256": "other", "host_invariants": "other"}, status: "False", reason: "PlistDrift"},
		{name: "sysctl", desired: "nope", ready: true, comps: map[string]string{"host_invariants": "other", "agent_config_sha256": "other"}, status: "False", reason: "SysctlDrift"},
		{name: "proto", desired: "nope", ready: true, comps: map[string]string{"guest_proto_range": "1..2"}, status: "False", reason: "ConfigDrift"},
		{name: "agent config", desired: "nope", ready: true, comps: map[string]string{"agent_config_sha256": "other"}, status: "False", reason: "ConfigDrift"},
		{name: "hash differs without a map", desired: "nope", ready: true, status: "False", reason: "ConfigDrift"},
		{name: "bad component json", desired: "nope", ready: true, badJSON: true, status: "False", reason: "ConfigDrift"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := applied
			rep.AutoUpdate = tc.auto
			rep.Ready = tc.ready
			v := Decide(rep, tc.desired, tc.comps, tc.badJSON)
			if v.Status != tc.status || v.Reason != tc.reason {
				t.Fatalf("got %s/%s (%s), want %s/%s", v.Status, v.Reason, v.Message, tc.status, tc.reason)
			}
		})
	}
}

func TestPrefixIs16Hex(t *testing.T) {
	dir := t.TempDir()
	bin := writeFile(t, filepath.Join(dir, "darwin-node"), []byte("binary-v1"))
	r := mustFingerprint(t, baseInput(bin))
	if r.Prefix != r.Hash[:16] {
		t.Fatalf("prefix %s hash %s", r.Prefix, r.Hash)
	}
}

func baseInput(bin string) Input {
	return Input{
		BinaryPath: bin,
		Probe:      Static{Invariants: map[string]string{"pmset.sleep": "0"}},
		Agent: AgentConfig{
			MaxVMs:            2,
			NetworkMode:       "nat",
			VMNetwork:         "nat",
			ReservedMemory:    "12Gi",
			SlotMemory:        "18Gi",
			ReservedCPU:       "2",
			ShutdownGrace:     "1m0s",
			AgentReadyTimeout: "2m0s",
			SupervisorMode:    "off",
		},
		GuestProtoMin: 1,
		GuestProtoMax: 1,
	}
}

func mustFingerprint(t *testing.T, in Input) Report {
	t.Helper()
	r, err := Fingerprint(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func writeFile(t *testing.T, path string, body []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func plistBody(node, ip, token string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<!-- secret comment ` + token + ` -->
<key>Label</key><string>io.darwin-node.node</string>
<key>ProgramArguments</key><array>
<string>/usr/local/bin/darwin-node</string>
<string>--nodename</string><string>` + node + `</string>
<string>--listen-address</string><string>` + ip + `</string>
<string>--max-vms</string><string>2</string>
<string>--network-mode</string><string>nat</string>
</array>
<key>EnvironmentVariables</key><dict>
<key>DARWIN_NODE_MAX_VMS</key><string>2</string>
<key>DARWIN_NODE_NODE_TOKEN</key><string>` + token + `</string>
<key>KUBECONFIG</key><string>/var/lib/darwin-node/kubeconfig</string>
</dict>
<key>UserName</key><string>miniuser</string>
</dict></plist>`
}
