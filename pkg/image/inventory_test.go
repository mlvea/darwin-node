package image

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListVerifiedReportsPulledRefDigestAndDiskBytes(t *testing.T) {
	root := t.TempDir()
	const (
		ref  = "ghcr.io/example/macos:15"
		dig  = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		disk = "disk-bytes"
	)
	commitVerified(t, root, ref, dig, []byte(disk), time.Unix(100, 0))

	got, err := ListVerified(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("verified images %d, want 1: %+v", len(got), got)
	}
	img := got[0]
	if img.Ref != ref {
		t.Fatalf("ref %q", img.Ref)
	}
	if img.ManifestDigest != dig {
		t.Fatalf("manifest %q", img.ManifestDigest)
	}
	if img.Repository != "ghcr.io/example/macos" {
		t.Fatalf("repository %q", img.Repository)
	}
	if img.SizeBytes != int64(len(disk)) {
		t.Fatalf("size %d, want disk.img bytes %d", img.SizeBytes, len(disk))
	}
	if !img.ModTime.Equal(time.Unix(100, 0)) {
		t.Fatalf("modtime %s", img.ModTime)
	}
}

func TestListVerifiedSkipsUnverifiedAndSeesEviction(t *testing.T) {
	root := t.TempDir()
	const (
		good = "ghcr.io/example/macos:good"
		dig  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	if _, err := ListVerified(root); err != nil {
		t.Fatal(err)
	}
	dir := commitVerified(t, root, good, dig, []byte("good-disk"), time.Unix(10, 0))

	// Unfinished pull: cache key directory without provenance.
	bare := CacheDir(root, "ghcr.io/example/macos:bare")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bare, "disk.img"), []byte("bare"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeImageRef(bare, "ghcr.io/example/macos:bare"); err != nil {
		t.Fatal(err)
	}

	// Provenance with no manifest digest is not a verified pull.
	nodig := CacheDir(root, "ghcr.io/example/macos:nodig")
	if err := os.MkdirAll(nodig, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nodig, "disk.img"), []byte("nodig"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeImageRef(nodig, "ghcr.io/example/macos:nodig"); err != nil {
		t.Fatal(err)
	}
	if err := WriteProvenance(nodig, Provenance{Files: map[string]string{}}); err != nil {
		t.Fatal(err)
	}

	// Recorded disk size that does not match the file is not verified.
	mismatch := commitVerified(t, root, "ghcr.io/example/macos:badsize", "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", []byte("xx"), time.Unix(11, 0))
	prov, err := LoadProvenance(mismatch)
	if err != nil {
		t.Fatal(err)
	}
	prov.Sizes["disk.img"] = 99
	if err := WriteProvenance(mismatch, prov); err != nil {
		t.Fatal(err)
	}

	got, err := ListVerified(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Ref != good {
		t.Fatalf("verified %+v, want only %s", got, good)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	got, err = ListVerified(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("evicted image still listed: %+v", got)
	}
}

func commitVerified(t *testing.T, root, ref, manifest string, disk []byte, mod time.Time) string {
	t.Helper()
	dir := CacheDir(root, ref)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disk.img"), disk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeImageRef(dir, ref); err != nil {
		t.Fatal(err)
	}
	if err := WriteProvenance(dir, Provenance{
		Files:          map[string]string{},
		Sizes:          map[string]int64{"disk.img": int64(len(disk))},
		ManifestDigest: manifest,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, ProvenanceFile), mod, mod); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, mod, mod); err != nil {
		t.Fatal(err)
	}
	return dir
}
