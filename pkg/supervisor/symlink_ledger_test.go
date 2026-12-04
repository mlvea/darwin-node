package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteStartedLedgerDoesNotFollowPodDirSymlink(t *testing.T) {
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "pod")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := WriteStartedLedger(link, StartedLedger{PodUID: "uid-1"})
	entries, rerr := os.ReadDir(outside)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == "canary" {
			continue
		}
		if name == startedLedgerFile || strings.HasPrefix(name, ".started") {
			t.Fatalf("started ledger wrote %s into the symlink target (err %v)", name, err)
		}
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v ledger %v", got, rerr, err)
	}
}
