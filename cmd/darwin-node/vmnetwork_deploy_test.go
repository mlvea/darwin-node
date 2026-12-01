package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repoPath(t *testing.T, parts ...string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	return filepath.Join(append([]string{root}, parts...)...)
}

func readText(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// argValue returns the plist string that follows flag, which is stored
// as its own <string> element.
func argValue(text, flag string) (string, bool) {
	needle := "<string>" + flag + "</string>"
	i := strings.Index(text, needle)
	if i < 0 {
		return "", false
	}
	rest := text[i+len(needle):]
	open := strings.Index(rest, "<string>")
	if open < 0 {
		return "", false
	}
	rest = rest[open+len("<string>"):]
	close := strings.Index(rest, "</string>")
	if close < 0 {
		return "", false
	}
	return rest[:close], true
}

func TestLaunchdVMNetworkDefaultsNAT(t *testing.T) {
	node := readText(t, repoPath(t, "deploy", "launchd", "io.darwin-node.node.plist"))
	got, ok := argValue(node, "--vm-network")
	if !ok {
		t.Fatal("node plist does not pass --vm-network")
	}
	if got != "nat" {
		t.Fatalf("node --vm-network %q, want nat", got)
	}
	if v, ok := argValue(node, "--vm-supervisor"); ok && v == "on" {
		t.Fatal("node plist turned supervisors on; nat stays the default without that")
	}
	if strings.Contains(node, "<string>--vm-supervisor=on</string>") {
		t.Fatal("node plist turned supervisors on; nat stays the default without that")
	}
	for _, slot := range []string{"0", "1"} {
		text := readText(t, repoPath(t, "deploy", "launchd", "io.darwin-node.slot-"+slot+".plist"))
		got, ok := argValue(text, "--vm-network")
		if !ok {
			t.Fatalf("slot %s plist does not pass --vm-network", slot)
		}
		if got != "nat" {
			t.Fatalf("slot %s --vm-network %q, want nat", slot, got)
		}
	}
}

func TestDevStandalonePassesVMNetworkNAT(t *testing.T) {
	text := readText(t, repoPath(t, "hack", "dev-standalone.sh"))
	if !strings.Contains(text, "--vm-network=nat") {
		t.Fatal("dev-standalone.sh does not pass --vm-network=nat")
	}
	if strings.Contains(text, "--vm-network=userspace") {
		t.Fatal("dev-standalone.sh opts into userspace")
	}
}
