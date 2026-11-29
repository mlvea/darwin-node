//go:build !darwin

package image

import "github.com/mlvea/darwin-node/internal/clonefile"

// cloneOneFile uses the documented non-darwin behaviour of clonefile.File:
// clonefile(2) does not exist, so the bytes are copied. Darwin does not
// use this fallback when clonefile returns ENOTSUP.
func cloneOneFile(src, dst string) error {
	if err := refuseCloneSource(src); err != nil {
		return err
	}
	return clonefile.File(src, dst)
}
