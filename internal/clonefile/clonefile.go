// Package clonefile wraps APFS clonefile with a copy fallback.
package clonefile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mlvea/darwin-node/internal/safepath"

	"golang.org/x/sys/unix"
)

// File copies src to dst using clonefile on Darwin/APFS, else a regular copy.
// A symlink is refused. clonefile(CLONE_NOFOLLOW) would copy the link
// itself, and the next open would read the other pod's disk.
func File(src, dst string) error {
	if err := safepath.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to copy symlink %s", src)
	}
	if dstInfo, lerr := os.Lstat(dst); lerr == nil && dstInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to copy through symlink %s", dst)
	}
	_ = os.Remove(dst)
	if runtime.GOOS == "darwin" {
		if err := clonefile(src, dst); err == nil {
			dstInfo, serr := os.Lstat(dst)
			if serr == nil && dstInfo.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(dst)
				return fmt.Errorf("refusing to copy symlink %s", src)
			}
			return nil
		}
		// Fall through to copy on non-APFS (e.g. some CI volumes).
	}
	return copyFile(src, dst)
}

// Dir recursively copies the src tree to dst, clonefile'ing every file
// (CoW on APFS). dst must not exist.
func Dir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", src)
	}
	if err := safepath.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	return filepath.Walk(src, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case fi.IsDir():
			if rel == "." {
				return nil
			}
			return os.Mkdir(target, fi.Mode().Perm())
		case fi.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		default:
			return File(path, target)
		}
	})
}

func copyFile(src, dst string) error {
	// O_NOFOLLOW: a disk.img symlink must not be copied from another pod.
	in, err := os.OpenFile(src, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open src: %w", err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := safepath.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode())
	if err != nil {
		return fmt.Errorf("open dst: %w", err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
