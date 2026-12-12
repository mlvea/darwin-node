package debug

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotWriteDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "snap.json")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "snap.json")
	if err := os.Symlink(canary, link); err != nil {
		t.Fatal(err)
	}
	err := Snapshot{}.Write(link)
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("snapshot write followed a symlink: %q err %v write %v", got, rerr, err)
	}
}
