package supervised

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSpawnProcessDoesNotAppendThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "log")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "slot.log")
	if err := os.Symlink(canary, logPath); err != nil {
		t.Fatal(err)
	}
	p, err := spawnProcess("/bin/sh", []string{"-c", "echo pwned"}, logPath)
	if p != nil {
		<-p.done
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("supervisor log followed a symlink: %q err %v spawn %v", got, rerr, err)
	}
}

func TestTransientPlistDoesNotFollowTmpSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(dir, "io.darwin-node.slot-0.plist.tmp")); err != nil {
		t.Fatal(err)
	}
	_, err := WriteTransientSlotPlist(dir, SlotJob{
		Slot: 0,
		Args: []string{"/usr/local/bin/darwin-node", "--role=supervisor", "--slot=0"},
	})
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("plist write followed a symlink: %q err %v write %v", got, rerr, err)
	}
}
