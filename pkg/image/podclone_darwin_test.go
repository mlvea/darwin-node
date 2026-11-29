//go:build darwin

package image

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloneOverlayClonefileOnAPFS(t *testing.T) {
	src := writeImageFiles(t)
	dest := filepath.Join(t.TempDir(), "pod")
	ov, err := CloneOverlay(LocalImage{DiskPath: src.disk, AuxPath: src.aux}, dest)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(ov.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != "DISK" {
		t.Fatalf("disk %q", disk)
	}
	aux, err := os.ReadFile(ov.AuxPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(aux) != "AUX" {
		t.Fatalf("aux %q", aux)
	}
	fi, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("pod dir mode %o, want 0700", fi.Mode().Perm())
	}
}
