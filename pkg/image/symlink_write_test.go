package image

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteImageRefDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(dir, RefFile)); err != nil {
		t.Fatal(err)
	}
	err := writeImageRef(dir, "example.com/macos:15")
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("image ref write followed a symlink: %q err %v write %v", got, rerr, err)
	}
}

func TestPackDirDoesNotFollowConfigSymlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "disk.img"), []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aux.img"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	canary := filepath.Join(outside, "config.json")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	err := PackDir(dir, Config{HardwareModelData: "hw"})
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("pack followed config.json symlink: %q err %v pack %v", got, rerr, err)
	}
}

func TestCloneOverlayRejectsSymlinkedParent(t *testing.T) {
	src := writeImageFiles(t)
	base := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "pods")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "pods", "uid")
	_, err := CloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: src.aux}, dest)
	if _, statErr := os.Lstat(filepath.Join(outside, "uid")); statErr == nil {
		t.Fatalf("overlay directory was created through a parent symlink (err %v)", err)
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v clone %v", got, rerr, err)
	}
}

func TestOverlayRemoveDoesNotFollowParentSymlink(t *testing.T) {
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "pod"), 0o700); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(outside, "pod", "disk.img")
	if err := os.WriteFile(disk, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "pods")); err != nil {
		t.Fatal(err)
	}
	err := Overlay{Dir: filepath.Join(base, "pods", "pod")}.Remove()
	got, rerr := os.ReadFile(disk)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("overlay remove followed a parent symlink: %q err %v remove %v", got, rerr, err)
	}
}
