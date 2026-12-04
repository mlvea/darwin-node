package engine

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mlvea/darwin-node/internal/safepath"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/image"
)

const defaultPodCacheMaxAge = 24 * time.Hour

// RecoverCache deletes cache/pods/<uid> directories that are not held in
// slots. A negative maxAge removes every unheld directory, whatever its
// mtime. Zero defaults to 24h, which is only for callers that still want a
// grace period. Startup does not: a crash kills the VMs, so a young
// directory is secrets and an overlay, not a live machine. Unheld
// directories are never Rebuild'd into the slot table.
func RecoverCache(cacheDir string, slots *capacity.Slots, maxAge time.Duration) error {
	if cacheDir == "" {
		return nil
	}
	immediate := maxAge < 0
	if !immediate && maxAge <= 0 {
		maxAge = defaultPodCacheMaxAge
	}
	podsDir := filepath.Join(cacheDir, "pods")
	// ReadDir follows a symlink. A pods path that is not a real directory
	// is removed as itself so the sweep cannot delete another tree.
	fi, err := os.Lstat(podsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return os.Remove(podsDir)
	}
	entries, err := os.ReadDir(podsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	now := time.Now()
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		uid := ent.Name()
		if slots != nil && slots.Holds(uid) {
			continue
		}
		if !immediate {
			info, err := ent.Info()
			if err != nil {
				continue
			}
			if now.Sub(info.ModTime()) <= maxAge {
				continue
			}
		}
		if err := safepath.RemoveAll(filepath.Join(podsDir, uid)); err != nil {
			return err
		}
	}
	return nil
}

// Recover republishes committed cache stores, then deletes unheld pod
// directories and warm-pool leftovers from the previous process. Called
// from New so production gets crash recovery without a cmd/darwin-node
// change. A store-recovery error does not skip the sweeps. Cache stores
// are not snapshotted from the orphan dirs: a crash loses the in-progress
// run, which is the cache-volume rule.
func (e *Engine) Recover() error {
	if e == nil {
		return nil
	}
	// Remember who owned these directories before the sweep deletes them.
	// The pods are reconciled from that set when virtual-kubelet creates
	// them again.
	e.noteInterruptedPods()
	// A live supervisor still owns the VM. Claim its slot before the
	// sweep so the pod directory, the agent token, and the disk stay.
	errSup := e.recoverSupervisors()
	errImages := image.Recover(e.cfg.CacheDir)
	errStores := recoverCacheStores(e.cfg.CacheDir)
	// Negative maxAge: no grace period. A slot claimed for a live
	// supervisor is skipped. Every other directory is secrets and an
	// overlay, not a machine this process can reach.
	errPods := RecoverCache(e.cfg.CacheDir, e.slots, -1)
	errWarm := e.sweepWarmOrphans()
	errBoots := consumeAbandonedBoots(e.cfg.CacheDir, e.slots)
	if errImages != nil {
		return errImages
	}
	if errStores != nil {
		return errStores
	}
	if errPods != nil {
		return errPods
	}
	if errWarm != nil {
		return errWarm
	}
	if errBoots != nil {
		return errBoots
	}
	return errSup
}

// sweepWarmOrphans removes cache/warm from a previous process. The pool
// has not started yet (New calls Recover first); once it has, it owns
// those directories and stopWarmEntry deletes them. Agent tokens live
// here, next to the multi-GB overlay under cache/pods/<warm-slot>, which
// the pod sweep removes because that slot is not held.
func (e *Engine) sweepWarmOrphans() error {
	if e.cfg.CacheDir == "" || e.warmCancel != nil {
		return nil
	}
	return safepath.RemoveAll(filepath.Join(e.cfg.CacheDir, "warm"))
}

// recoverCacheStores heals every cache-store entry under cacheDir.
// Snapshot swaps are two renames (live to name.old, then name.tmp to live).
// A crash between them leaves the last committed tree only at name.old;
// a crash beside a live store leaves name.tmp and sometimes name.old as
// leftovers. name.tmp is never published: a half-copied clone and a
// finished clone are the same shape on disk.
func recoverCacheStores(cacheDir string) error {
	if cacheDir == "" {
		return nil
	}
	root := filepath.Join(cacheDir, cacheStoreDirName)
	fi, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return os.Remove(root)
	}
	nsEnts, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var first error
	remember := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	for _, ns := range nsEnts {
		if !ns.IsDir() {
			continue
		}
		dir := filepath.Join(root, ns.Name())
		ents, err := os.ReadDir(dir)
		if err != nil {
			remember(err)
			continue
		}
		bases := map[string]struct{}{}
		for _, ent := range ents {
			n := ent.Name()
			switch {
			case strings.HasSuffix(n, ".tmp"):
				bases[strings.TrimSuffix(n, ".tmp")] = struct{}{}
			case strings.HasSuffix(n, ".old"):
				bases[strings.TrimSuffix(n, ".old")] = struct{}{}
			default:
				bases[n] = struct{}{}
			}
		}
		for base := range bases {
			if base == "" || base == "." || base == ".." {
				continue
			}
			remember(recoverCacheStore(filepath.Join(dir, base)))
		}
	}
	return first
}

// recoverCacheStore makes store the last committed snapshot.
// Store present: it wins; .tmp and .old are leftovers.
// Store missing and .old present: .old is the committed tree (crash
// between the two renames, or after .tmp was removed).
// Otherwise .tmp is an uncommitted clone and is removed.
func recoverCacheStore(store string) error {
	tmp := store + ".tmp"
	old := store + ".old"
	storeOK, err := pathExists(store)
	if err != nil {
		return err
	}
	tmpOK, err := pathExists(tmp)
	if err != nil {
		return err
	}
	oldOK, err := pathExists(old)
	if err != nil {
		return err
	}
	if storeOK {
		if tmpOK {
			if err := safepath.RemoveAll(tmp); err != nil {
				return err
			}
		}
		if oldOK {
			if err := safepath.RemoveAll(old); err != nil {
				return err
			}
		}
		return nil
	}
	if tmpOK {
		if err := safepath.RemoveAll(tmp); err != nil {
			return err
		}
	}
	if oldOK {
		if err := os.Rename(old, store); err != nil {
			return err
		}
	}
	return nil
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
