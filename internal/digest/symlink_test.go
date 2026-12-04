package digest

import (
	"os"
	"path/filepath"
	"testing"

	ocidigest "github.com/opencontainers/go-digest"
)

func TestWriteSidecarDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "disk.img")
	if err := os.WriteFile(file, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, file+Suffix); err != nil {
		t.Fatal(err)
	}
	sum := ocidigest.NewDigestFromEncoded(ocidigest.SHA256, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	err := WriteSidecar(file, sum)
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("sidecar write followed a symlink: %q err %v write %v", got, rerr, err)
	}
}
