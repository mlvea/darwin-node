package clonefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileDoesNotCreateThroughParentSymlink(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "parent")
	if err := os.Symlink(outside, parent); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(base, "src")
	if err := os.WriteFile(src, []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := File(src, filepath.Join(parent, "disk.img"))
	if _, statErr := os.Lstat(filepath.Join(outside, "disk.img")); statErr == nil {
		t.Fatalf("clone created disk.img through a parent symlink (err %v)", err)
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v (clone err %v)", got, rerr, err)
	}
}
