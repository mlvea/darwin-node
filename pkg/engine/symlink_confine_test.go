package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareCachesRejectsSymlinkedCacheDir(t *testing.T) {
	e := testEngine(t)
	outside := t.TempDir()
	canary := filepath.Join(outside, "secret")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	uid := "uid-cache-link"
	caches := filepath.Join(e.cfg.CacheDir, "pods", uid, "caches")
	if err := os.MkdirAll(filepath.Dir(caches), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, caches); err != nil {
		t.Fatal(err)
	}
	pod := cachePod("p", uid, map[string]string{
		"cache.darwin.node/derived": "/Users/mac/Library/Developer/Xcode/DerivedData",
	})
	_, _, err := e.prepareCaches(pod)
	if err == nil {
		t.Fatal("prepareCaches followed a symlink cache directory")
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "derived")); statErr == nil {
		t.Fatal("created the cache directory inside the symlink target")
	}
}

func TestWriteTokenFileDoesNotFollowControlDirSymlink(t *testing.T) {
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "control")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := writeTokenFile(filepath.Join(link, "agent-token"), "secret-token")
	entries, rerr := os.ReadDir(outside)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, ent := range entries {
		if ent.Name() != "canary" {
			t.Fatalf("wrote %s into the symlink target (err %v)", ent.Name(), err)
		}
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
}

func TestWriteAbandonedBootsDoesNotFollowTmpSymlink(t *testing.T) {
	cache := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(cache, abandonedBootsFile+".tmp")); err != nil {
		t.Fatal(err)
	}
	err := writeAbandonedBoots(cache, []abandonedBoot{{ID: "pod-1", Kind: abandonedPodKind, Ref: "img"}})
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("abandoned boot write followed a symlink: %q err %v write %v", got, rerr, err)
	}
}

func TestConsumeAbandonedBootsDoesNotFollowPodsSymlink(t *testing.T) {
	cache := t.TempDir()
	outside := t.TempDir()
	id := "poduid1"
	if err := os.MkdirAll(filepath.Join(outside, id), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, id, "secret")
	if err := os.WriteFile(secret, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cache, "pods")); err != nil {
		t.Fatal(err)
	}
	record := []byte(`[{"id":"poduid1","kind":"pod","ref":"img"}]` + "\n")
	if err := os.WriteFile(filepath.Join(cache, abandonedBootsFile), record, 0o600); err != nil {
		t.Fatal(err)
	}
	err := consumeAbandonedBoots(cache, nil)
	got, rerr := os.ReadFile(secret)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("abandoned boot sweep followed pods symlink: %q err %v sweep %v", got, rerr, err)
	}
}

func TestRemoveWithinDoesNotFollowParentSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "victim"), 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "victim", "keep")
	if err := os.WriteFile(keep, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "images")); err != nil {
		t.Fatal(err)
	}
	err := removeWithin(root, filepath.Join(root, "images", "victim"))
	got, rerr := os.ReadFile(keep)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("removeWithin followed a parent symlink: %q err %v remove %v", got, rerr, err)
	}
}
