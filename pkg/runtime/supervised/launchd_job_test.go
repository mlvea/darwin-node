package supervised

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransientSlotPlistIsNotPersistent(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteTransientSlotPlist(dir, SlotJob{
		Slot:   0,
		Args:   []string{"/usr/local/bin/darwin-node", "--role=supervisor", "--slot=0", "--runtime=vz", "--vm-supervisor-run-dir=/var/run/darwin-node"},
		Stdout: filepath.Join(dir, "slot-0.stdout.log"),
		Stderr: filepath.Join(dir, "slot-0.stderr.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir {
		t.Fatalf("plist %s, want it under %s", path, dir)
	}
	if !strings.HasPrefix(filepath.Base(path), "io.darwin-node.slot-0") {
		t.Fatalf("name %s", filepath.Base(path))
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Contains(text, "RunAtLoad") {
		t.Fatalf("transient plist sets RunAtLoad:\n%s", text)
	}
	if !strings.Contains(text, "<key>KeepAlive</key>") || !strings.Contains(text, "<false/>") {
		t.Fatalf("KeepAlive is not false:\n%s", text)
	}
	if strings.Contains(text, "SuccessfulExit") {
		t.Fatalf("KeepAlive is still SuccessfulExit:\n%s", text)
	}
	if strings.Contains(text, "io.darwin-node.node") {
		t.Fatal("slot plist names the node agent")
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
}

func TestSweepRemovesStaleSlotPlistsAndKeepsNodeAgent(t *testing.T) {
	root := t.TempDir()
	agents := filepath.Join(root, "Library", "LaunchAgents")
	daemons := filepath.Join(root, "Library", "LaunchDaemons")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(daemons, 0o755); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(agents, "io.darwin-node.node.plist")
	slot0 := filepath.Join(agents, "io.darwin-node.slot-0.plist")
	slot1 := filepath.Join(daemons, "io.darwin-node.slot-1.plist")
	other := filepath.Join(agents, "com.example.other.plist")
	for _, p := range []string{node, slot0, slot1, other} {
		if err := os.WriteFile(p, []byte("<plist/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := SweepStaleSlotJobs([]string{slot0, slot1, node, other}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{node, other} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s was removed: %v", p, err)
		}
	}
	for _, p := range []string{slot0, slot1} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still present: %v", p, err)
		}
	}
}

func TestDefaultTransientDirIsVarRun(t *testing.T) {
	if got := TransientJobDir(); got != "/var/run/darwin-node" {
		t.Fatalf("transient dir %s", got)
	}
}
