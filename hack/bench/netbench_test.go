package bench_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNetbenchSkipsWithoutPeer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "result.json")
	cmd := exec.Command("bash", scriptPath(t))
	cmd.Env = append(os.Environ(), "DARWIN_NODE_NETBENCH_PEER=", "DARWIN_NODE_NETBENCH_OUT="+out)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	doc := readResult(t, out)
	if doc["status"] != "skipped" || doc["decision"] != "skipped" || doc["hardware_pending"] != true {
		t.Fatalf("result %+v", doc)
	}
}

func TestNetbenchRejectsLoopback(t *testing.T) {
	out := filepath.Join(t.TempDir(), "result.json")
	cmd := exec.Command("bash", scriptPath(t))
	cmd.Env = append(os.Environ(), "DARWIN_NODE_NETBENCH_PEER=127.0.0.1", "DARWIN_NODE_NETBENCH_OUT="+out)
	err := cmd.Run()
	if err == nil {
		t.Fatal("loopback peer was accepted")
	}
	doc := readResult(t, out)
	if doc["decision"] == "keep_userspace" {
		t.Fatal("loopback produced a pass")
	}
}

func TestNetbenchScriptCarriesPassBar(t *testing.T) {
	body, err := os.ReadFile(scriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, needle := range []string{
		"2.5", "0.90", "1.5", "0.05", "0.10", "EMSGSIZE", "ENOBUFS",
		"1500", "9000", "16384", "32768", "iperf3", "hardware_pending",
		"keep_userspace", "escalate_vsock_proxy",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("script missing %s", needle)
		}
	}
	docs, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "netbench.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docs), "hardware-pending") && !strings.Contains(string(docs), "Hardware-pending") && !strings.Contains(strings.ToLower(string(docs)), "hardware-pending") {
		t.Fatal("docs/netbench.md does not say the harness is hardware-pending")
	}
}

func scriptPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "hack", "bench", "netbench.sh")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func readResult(t *testing.T, path string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, body)
	}
	return doc
}
