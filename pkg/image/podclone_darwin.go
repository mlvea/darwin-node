//go:build darwin

package image

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// cloneOneFile is clonefile(2) of one regular file. ENOTSUP (a volume that
// is not APFS) is returned as an error. This path does not copy the bytes:
// a silent full copy would hide a pod disk that is not a clone.
func cloneOneFile(src, dst string) error {
	if err := refuseCloneSource(src); err != nil {
		return err
	}
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err != nil {
		return wrapClonefileError(src, err)
	}
	dstInfo, err := os.Lstat(dst)
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	if dstInfo.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(dst)
		return fmt.Errorf("refusing to clone symlink %s", src)
	}
	return nil
}
