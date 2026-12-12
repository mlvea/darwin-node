package safepath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMkdirAllRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(base, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := MkdirAll(filepath.Join(link, "child"), 0o700)
	if !errors.Is(err, ErrSymlink) {
		t.Fatalf("err %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "child")); statErr == nil {
		t.Fatal("created a directory through a symlink")
	}
}

func TestWriteFileRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	canary := filepath.Join(t.TempDir(), "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "file")
	if err := os.Symlink(canary, link); err != nil {
		t.Fatal(err)
	}
	err := WriteFile(link, []byte("pwned"), 0o644)
	if !errors.Is(err, ErrSymlink) {
		t.Fatalf("err %v", err)
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
	if _, statErr := os.Lstat(link); statErr != nil || !isSymlink(link) {
		t.Fatal("symlink was removed")
	}
}

func TestRemoveAllDoesNotFollowParentSymlink(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "pod"), 0o700); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(outside, "pod", "disk.img")
	if err := os.WriteFile(disk, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "pods")); err != nil {
		t.Fatal(err)
	}
	err := RemoveAll(filepath.Join(base, "pods", "pod"))
	if !errors.Is(err, ErrSymlink) {
		t.Fatalf("err %v", err)
	}
	got, rerr := os.ReadFile(disk)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
}

func TestRemoveAllUnlinksFinalSymlinkOnly(t *testing.T) {
	base := t.TempDir()
	canary := filepath.Join(t.TempDir(), "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(canary, link); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("symlink still present: %v", err)
	}
	got, err := os.ReadFile(canary)
	if err != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, err)
	}
}

func TestRemoveAllDeletesRealTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tree")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("tree remains: %v", err)
	}
}

func isSymlink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}
