package image

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCloneOverlayRefusesExistingPodDir(t *testing.T) {
	src := writeImageFiles(t)
	dest := filepath.Join(t.TempDir(), "pod")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dest, "keep")
	if err := os.WriteFile(marker, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := CloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: src.aux}, dest)
	if err == nil {
		t.Fatal("clone reused an existing pod directory")
	}
	b, rerr := os.ReadFile(marker)
	if rerr != nil || string(b) != "stale" {
		t.Fatalf("existing pod dir was modified: %q %v", b, rerr)
	}
	if _, err := os.Stat(filepath.Join(dest, "disk.img")); err == nil {
		t.Fatal("clone wrote into an existing pod directory")
	}
}

func TestCloneOverlayRemovesPartialPodDir(t *testing.T) {
	src := writeImageFiles(t)
	dest := filepath.Join(t.TempDir(), "pods", "uid", "overlay")
	_, err := CloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: filepath.Join(t.TempDir(), "missing-aux.img")}, dest)
	if err == nil {
		t.Fatal("missing aux was cloned")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("partial pod dir %s remained after clone failure: %v", dest, statErr)
	}
}

func TestCloneOverlayClonesFilesIndividually(t *testing.T) {
	src := writeImageFiles(t)
	extra := filepath.Join(filepath.Dir(src.disk), "config.json")
	if err := os.WriteFile(extra, []byte(`{"secret":"do-not-copy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	clone := func(from, to string) error {
		calls = append(calls, filepath.Base(from)+"->"+filepath.Base(to))
		if fi, err := os.Lstat(from); err != nil || fi.IsDir() {
			t.Fatalf("cloner was given %s (dir=%v err=%v)", from, fi != nil && fi.IsDir(), err)
		}
		return cloneOneFile(from, to)
	}
	dest := filepath.Join(t.TempDir(), "pod")
	ov, err := cloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: src.aux}, dest, clone)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "disk.img->disk.img" || calls[1] != "aux.img->aux.img" {
		t.Fatalf("clone calls %v, want per-file disk.img and aux.img", calls)
	}
	fi, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("pod dir mode %o, want 0700", fi.Mode().Perm())
	}
	disk, err := os.ReadFile(ov.DiskPath)
	if err != nil || string(disk) != "DISK" {
		t.Fatalf("disk %q %v", disk, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "config.json")); err == nil {
		t.Fatal("directory clone copied config.json")
	}
}

func TestCloneOverlayENOTSUPDoesNotCopy(t *testing.T) {
	src := writeImageFiles(t)
	dest := filepath.Join(t.TempDir(), "pod")
	clone := func(from, to string) error {
		return syscall.ENOTSUP
	}
	_, err := cloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: src.aux}, dest, clone)
	if err == nil || !errors.Is(err, syscall.ENOTSUP) {
		t.Fatalf("err %v, want ENOTSUP and not a successful full copy", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("pod dir remained after ENOTSUP: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "disk.img")); !os.IsNotExist(statErr) {
		t.Fatal("ENOTSUP fell back to a full copy of disk.img")
	}
}

func TestWrapClonefileErrorRefusesFullCopy(t *testing.T) {
	err := wrapClonefileError("disk.img", syscall.ENOTSUP)
	if err == nil || !errors.Is(err, syscall.ENOTSUP) {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(err.Error(), "ENOTSUP") || !strings.Contains(err.Error(), "refusing a full copy") {
		t.Fatalf("err %v, want a clear refusal to copy", err)
	}
}

func TestCloneOverlayRefusesSymlinkSource(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "other-pod")
	if err := os.WriteFile(secret, []byte("OTHER"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "disk.img")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	aux := filepath.Join(dir, "aux.img")
	if err := os.WriteFile(aux, []byte("AUX"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "pod")
	_, err := CloneOverlay(LocalImage{DiskPath: link, AuxPath: aux}, dest)
	if err == nil {
		t.Fatal("symlink disk was cloned")
	}
	if b, rerr := os.ReadFile(filepath.Join(dest, "disk.img")); rerr == nil && string(b) == "OTHER" {
		t.Fatal("clone followed a symlink into another pod's disk")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("failed symlink clone left %s: %v", dest, statErr)
	}
}

type imageFiles struct {
	disk string
	aux  string
}

func writeImageFiles(t *testing.T) imageFiles {
	t.Helper()
	dir := t.TempDir()
	disk := filepath.Join(dir, "disk.img")
	aux := filepath.Join(dir, "aux.img")
	if err := os.WriteFile(disk, []byte("DISK"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aux, []byte("AUX"), 0o644); err != nil {
		t.Fatal(err)
	}
	return imageFiles{disk: disk, aux: aux}
}
