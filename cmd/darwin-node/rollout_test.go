package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/hostconfig"
)

func TestRolloutFlagRejectsUnknownRing(t *testing.T) {
	_, err := resolveForTest(t, nil, []string{"--rollout-ring", "prod"})
	if err == nil || !strings.Contains(err.Error(), "rollout ring") {
		t.Fatalf("err %v", err)
	}
}

func TestRolloutFlagRejectsNonPositiveInterval(t *testing.T) {
	_, err := resolveForTest(t, nil, []string{"--host-config-interval", "0s"})
	if err == nil || !strings.Contains(err.Error(), "host config interval") {
		t.Fatalf("err %v", err)
	}
}

func TestRolloutFlagBeatsEnv(t *testing.T) {
	got := rolloutFromArgs(t, map[string]string{
		"DARWIN_NODE_ROLLOUT_RING":         "stable",
		"DARWIN_NODE_HOST_CONFIG_INTERVAL": "2m",
		"DARWIN_NODE_PF_ANCHOR":            "/etc/pf.anchors/from-env",
		"DARWIN_NODE_SUPERVISOR_BINARY":    "/usr/local/bin/from-env",
		"DARWIN_NODE_LAUNCHD_PLISTS":       "/Library/LaunchDaemons/from-env.plist",
	}, []string{
		"--rollout-ring", "canary",
		"--host-config-interval", "1m",
		"--pf-anchor", "/etc/pf.anchors/from-flag",
		"--supervisor-binary", "/usr/local/bin/from-flag",
		"--launchd-plist", "/Library/LaunchDaemons/a.plist",
		"--launchd-plist", "/Library/LaunchDaemons/b.plist",
	})
	if got.Ring != "canary" || got.HostConfigInterval.String() != "1m0s" {
		t.Fatalf("flag did not win: %+v", got)
	}
	if got.PfAnchor != "/etc/pf.anchors/from-flag" || got.SupervisorBinary != "/usr/local/bin/from-flag" {
		t.Fatalf("paths %+v", got)
	}
	if len(got.LaunchdPlists) != 2 || got.LaunchdPlists[0] != "/Library/LaunchDaemons/a.plist" {
		t.Fatalf("plists %v", got.LaunchdPlists)
	}
}

func TestRolloutEnvWhenFlagOmitted(t *testing.T) {
	got := rolloutFromArgs(t, map[string]string{
		"DARWIN_NODE_ROLLOUT_RING":         "early",
		"DARWIN_NODE_HOST_CONFIG_INTERVAL": "90s",
	}, nil)
	if got.Ring != "early" || got.HostConfigInterval.String() != "1m30s" {
		t.Fatalf("%+v", got)
	}
}

func TestRolloutChartNotes(t *testing.T) {
	vals := loadChartValues(t)
	notes := renderChartFile(t, "templates/NOTES.txt", vals)
	if !strings.Contains(notes, "--host-config-interval=5m") {
		t.Fatalf("notes:\n%s", notes)
	}
	if strings.Contains(notes, "--rollout-ring=") {
		t.Fatalf("empty ring printed a flag:\n%s", notes)
	}
	vals["rollout"] = map[string]any{"ring": "canary", "hostConfigInterval": "1m"}
	notes = renderChartFile(t, "templates/NOTES.txt", vals)
	if !strings.Contains(notes, "--rollout-ring=canary") || !strings.Contains(notes, "--host-config-interval=1m") {
		t.Fatalf("notes:\n%s", notes)
	}

	vals["rollout"] = map[string]any{"ring": "prod", "hostConfigInterval": "5m"}
	b, err := os.ReadFile(chartPath(t, "templates/NOTES.txt"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = executeChartFile("templates/NOTES.txt", b, vals)
	if err == nil || !strings.Contains(err.Error(), "rollout.ring") {
		t.Fatalf("err %v", err)
	}
}

func TestRolloutRingEmptyIsUnset(t *testing.T) {
	got := rolloutFromArgs(t, nil, nil)
	if got.Ring != "" {
		t.Fatalf("ring %q", got.Ring)
	}
	if got.HostConfigInterval != dnconfig.DefaultHostConfigInterval {
		t.Fatalf("interval %s", got.HostConfigInterval)
	}
}

func TestHostConfigInputIgnoresPerHostFields(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "darwin-node")
	if err := os.WriteFile(bin, []byte("binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := hostconfig.Static{Invariants: map[string]string{"pmset.sleep": "0"}}
	base := dnconfig.Default()
	ctx := dnconfig.WithRollout(dnconfig.WithSupervisor(context.Background(), dnconfig.DefaultSupervisor()), dnconfig.DefaultRollout())
	clean := hostConfigInputFrom(ctx, base)
	clean.BinaryPath = bin
	clean.Probe = probe

	dirtyCfg := base
	dirtyCfg.NodeName = "mac-mini-secret-host"
	dirtyCfg.ProviderID = "darwin://C02SERIAL99"
	dirtyCfg.ListenAddress = "10.9.9.9"
	dirtyCfg.BridgeInterface = "en9"
	dirtyCfg.CacheDir = "/var/lib/cache-secret"
	dirtyCfg.KubeConfig = "/var/lib/secret-kubeconfig"
	dirtyCfg.CertPath = "/var/lib/tls.crt"
	dirtyCfg.KeyPath = "/var/lib/tls.key"
	dirtyCfg.ClientCA = "/var/lib/ca.crt"
	dirtyCfg.SSHPassword = "hunter2-password"
	dirtyCfg.SSHPrivateKey = "/Users/mini/.ssh/id_ed25519"
	dirtyCfg.MetricsAddress = "10.9.9.9:9102"
	dirtyCfg.ImagePolicyPath = ""
	dirty := hostConfigInputFrom(ctx, dirtyCfg)
	dirty.BinaryPath = bin
	dirty.Probe = probe

	ra, err := hostconfig.Fingerprint(context.Background(), clean)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := hostconfig.Fingerprint(context.Background(), dirty)
	if err != nil {
		t.Fatal(err)
	}
	if ra.Hash != rb.Hash {
		t.Fatal("per-host config changed the fingerprint")
	}
	in := string(ra.Canonical)
	for _, secret := range []string{"mac-mini-secret-host", "C02SERIAL99", "10.9.9.9", "hunter2-password", "id_ed25519", "secret-kubeconfig", "cache-secret"} {
		if strings.Contains(in, secret) {
			t.Fatalf("hash input contains %q", secret)
		}
	}
	if base.NodeName != "" && strings.Contains(in, base.NodeName) {
		t.Fatalf("node name %q is in the hash input", base.NodeName)
	}

	slot := dirtyCfg
	slot.MaxVMs = 1
	changed := hostConfigInputFrom(ctx, slot)
	changed.BinaryPath = bin
	changed.Probe = probe
	rc, err := hostconfig.Fingerprint(context.Background(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Hash == ra.Hash {
		t.Fatal("slot capacity did not change the fingerprint")
	}

	// Two different collector URLs are the same fleet flag (otel is on)
	// and neither address is hashed.
	left := dirtyCfg
	left.OTELEndpoint = "http://10.1.1.1:4317"
	right := dirtyCfg
	right.OTELEndpoint = "http://10.2.2.2:4318"
	la := hostConfigInputFrom(ctx, left)
	lb := hostConfigInputFrom(ctx, right)
	la.BinaryPath, lb.BinaryPath = bin, bin
	la.Probe, lb.Probe = probe, probe
	rl, err := hostconfig.Fingerprint(context.Background(), la)
	if err != nil {
		t.Fatal(err)
	}
	rr, err := hostconfig.Fingerprint(context.Background(), lb)
	if err != nil {
		t.Fatal(err)
	}
	if rl.Hash != rr.Hash {
		t.Fatal("otel endpoint changed the fingerprint")
	}
	if strings.Contains(string(rl.Canonical), "10.1.1.1") || strings.Contains(string(rr.Canonical), "10.2.2.2") {
		t.Fatal("otel endpoint is in the hash input")
	}
}

func rolloutFromArgs(t *testing.T, env map[string]string, args []string) dnconfig.Rollout {
	t.Helper()
	t.Setenv("DARWIN_NODE_SSH_PASSWORD", "")
	t.Setenv("VZ_SSH_PASSWORD", "")
	for k, v := range env {
		t.Setenv(k, v)
	}
	var got dnconfig.Rollout
	cmd, _, _, err := buildCommand(func(ctx context.Context, _ dnconfig.Config, _ bool, _ *shutdownGate) error {
		got = dnconfig.RolloutFrom(ctx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return got
}
