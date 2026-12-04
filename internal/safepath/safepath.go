// Package safepath creates, opens, and removes host files without
// following a symbolic link in the final path component or in the
// directory that contains it.
//
// An ancestor such as /var (a symlink to /private/var on macOS) is
// still resolved by the kernel. A symlink planted in a directory this
// process is about to write is not. The link is left in place.
package safepath

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrSymlink is returned when the path, or the directory that would
// contain it, is a symbolic link. Nothing was written or removed
// through that link.
var ErrSymlink = errors.New("refusing to follow a symlink")

// MkdirAll creates path and any missing parents. An existing directory
// is left unchanged. A symlink at path, or a parent that is a symlink,
// returns ErrSymlink.
func MkdirAll(path string, perm os.FileMode) error {
	path = filepath.Clean(path)
	if path == "" || path == "." {
		return nil
	}
	fi, err := os.Lstat(path)
	if err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: %w", path, ErrSymlink)
		}
		if fi.IsDir() {
			return nil
		}
		return fmt.Errorf("%s exists and is not a directory", path)
	}
	if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return fmt.Errorf("cannot create %s", path)
	}
	if err := MkdirAll(parent, perm); err != nil {
		return err
	}
	dfd, err := openDir(parent)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)
	name := filepath.Base(path)
	err = unix.Mkdirat(dfd, name, uint32(perm.Perm()))
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.EEXIST) {
		return err
	}
	var st unix.Stat_t
	if err := unix.Fstatat(dfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return fmt.Errorf("%s: %w", path, ErrSymlink)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("%s exists and is not a directory", path)
	}
	return nil
}

// WriteFile writes data to path, creating it if needed. A symlink is
// refused and left in place. Mode applies when the file is created.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	f, err := OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, werr := writeFull(f, data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// OpenAppend opens path for appending, creating it if needed.
func OpenAppend(path string, perm os.FileMode) (*os.File, error) {
	return OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, perm)
}

// Create is os.Create without following a symlink.
func Create(path string) (*os.File, error) {
	return OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// OpenFile opens path from its parent directory with O_NOFOLLOW. A
// symlink at path returns ErrSymlink and is not unlinked. A missing
// parent that is itself a symlink returns ErrSymlink.
func OpenFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	path = filepath.Clean(path)
	if path == "" || path == string(filepath.Separator) {
		return nil, fmt.Errorf("refusing to open %q", path)
	}
	dir, name := split(path)
	dfd, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dfd)

	var st unix.Stat_t
	err = unix.Fstatat(dfd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK:
		return nil, fmt.Errorf("%s: %w", path, ErrSymlink)
	case err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR:
		return nil, fmt.Errorf("%s is a directory", path)
	case err != nil && !errors.Is(err, unix.ENOENT):
		return nil, err
	case errors.Is(err, unix.ENOENT):
		if flag&os.O_CREATE == 0 {
			return nil, err
		}
		flag |= os.O_EXCL
	}
	fd, err := unix.Openat(dfd, name, flag|unix.O_NOFOLLOW, uint32(perm.Perm()))
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fmt.Errorf("%s: %w", path, ErrSymlink)
		}
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// RemoveAll deletes path. A symlink at the final component is unlinked
// and its target is left alone. A symlink parent is not opened, and
// nothing under the target is deleted. A missing path returns nil.
func RemoveAll(path string) error {
	path = filepath.Clean(path)
	if path == "" || path == "." || path == string(filepath.Separator) {
		return fmt.Errorf("refusing to remove %q", path)
	}
	dir, name := split(path)
	dfd, err := openDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer unix.Close(dfd)
	return removeAt(dfd, name)
}

func removeAt(dirfd int, name string) error {
	var st unix.Stat_t
	err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFLNK || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlinkat(dirfd, name, 0)
	}
	child, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return fmt.Errorf("%s: %w", name, ErrSymlink)
		}
		return err
	}
	defer unix.Close(child)
	names, err := readNames(child)
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := removeAt(child, n); err != nil {
			return err
		}
	}
	return unix.Unlinkat(dirfd, name, unix.AT_REMOVEDIR)
}

func readNames(fd int) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "")
	defer f.Close()
	return f.Readdirnames(-1)
}

func openDir(path string) (int, error) {
	if path == "" {
		path = "."
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err == nil {
		return fd, nil
	}
	// Linux returns ENOTDIR for O_DIRECTORY|O_NOFOLLOW on a symlink.
	// Darwin returns ELOOP. Either way the link is not a directory we own.
	if fi, lerr := os.Lstat(path); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return -1, fmt.Errorf("%s: %w", path, ErrSymlink)
	}
	return -1, err
}

func split(path string) (dir, name string) {
	dir, name = filepath.Split(path)
	dir = filepath.Clean(dir)
	if dir == "" {
		dir = "."
	}
	return dir, name
}

func writeFull(f *os.File, data []byte) (int, error) {
	n, err := f.Write(data)
	if err != nil || n == len(data) {
		return n, err
	}
	rest, err := io.Copy(f, &sliceReader{b: data[n:]})
	return n + int(rest), err
}

type sliceReader struct{ b []byte }

func (r *sliceReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}
