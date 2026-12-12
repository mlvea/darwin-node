package image

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mlvea/darwin-node/internal/safepath"
)

// cloneOverlay creates destDir fresh and clones disk.img and aux.img one
// file at a time. clone nil uses cloneOneFile. Any error removes destDir
// when this call created it. An existing destDir is left untouched.
func cloneOverlay(img LocalImage, destDir string, clone func(src, dst string) error) (ov Overlay, err error) {
	if destDir == "" || destDir == "." || destDir == string(filepath.Separator) {
		return Overlay{}, fmt.Errorf("pod directory %q is not a fresh directory", destDir)
	}
	if clone == nil {
		clone = cloneOneFile
	}
	if err = safepath.MkdirAll(filepath.Dir(destDir), 0o700); err != nil {
		return Overlay{}, err
	}
	if err = os.Mkdir(destDir, 0o700); err != nil {
		return Overlay{}, err
	}
	defer func() {
		if err != nil {
			_ = safepath.RemoveAll(destDir)
		}
	}()
	if err = os.Chmod(destDir, 0o700); err != nil {
		return Overlay{}, err
	}
	ov.Dir = destDir
	if img.DiskPath != "" {
		ov.DiskPath = filepath.Join(destDir, "disk.img")
		if err = clone(img.DiskPath, ov.DiskPath); err != nil {
			err = fmt.Errorf("clone disk: %w", err)
			return Overlay{}, err
		}
	}
	if img.AuxPath != "" {
		ov.AuxPath = filepath.Join(destDir, "aux.img")
		if err = clone(img.AuxPath, ov.AuxPath); err != nil {
			err = fmt.Errorf("clone aux: %w", err)
			return Overlay{}, err
		}
	}
	return ov, nil
}

func refuseCloneSource(src string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to clone symlink %s", src)
	}
	if fi.IsDir() {
		return fmt.Errorf("refusing to clone directory %s", src)
	}
	return nil
}

// wrapClonefileError turns ENOTSUP into an explicit refusal. A full copy
// is not a substitute for an APFS clone of a pod disk.
func wrapClonefileError(src string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOTSUP) {
		return fmt.Errorf("clonefile %s: volume does not support APFS clonefile (ENOTSUP); refusing a full copy: %w", filepath.Base(src), err)
	}
	return fmt.Errorf("clonefile %s: %w", filepath.Base(src), err)
}
