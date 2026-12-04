package disk

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCopySparseDoesNotTruncateSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "disk")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "disk.img")
	if err := os.Symlink(canary, link); err != nil {
		t.Fatal(err)
	}
	err := CopySparse(link, bytes.NewReader([]byte("pwned")), 5)
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("sparse copy followed a symlink: %q err %v copy %v", got, rerr, err)
	}
}
