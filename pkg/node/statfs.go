package node

import (
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

// statfsUsedFraction is (blocks-bfree)/blocks for the filesystem that
// contains path. It is the same used-fraction the image GC watermark
// compares against.
func statfsUsedFraction(path string) (float64, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, fmt.Errorf("statfs: empty path")
	}
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	if st.Blocks == 0 {
		return 0, fmt.Errorf("statfs %s: zero blocks", path)
	}
	if st.Bfree > st.Blocks {
		return 0, nil
	}
	used := st.Blocks - st.Bfree
	return float64(used) / float64(st.Blocks), nil
}
