package image

import (
	"fmt"

	"github.com/mlvea/darwin-node/internal/digest"
	"github.com/mlvea/darwin-node/internal/safepath"

	ocidigest "github.com/opencontainers/go-digest"
)

// LocalImage is a cached, verified image on disk.
type LocalImage struct {
	Dir      string
	Config   Config
	DiskPath string
	AuxPath  string
	DiskDig  ocidigest.Digest
	AuxDig   ocidigest.Digest
}

// Overlay is a per-pod CoW clone of disk+aux.
type Overlay struct {
	DiskPath string
	AuxPath  string
	Dir      string
}

// Verify checks sidecar digests when expected values are known.
func (i LocalImage) Verify() error {
	if i.DiskPath != "" {
		if err := digest.Verify(i.DiskPath, i.DiskDig); err != nil {
			return fmt.Errorf("disk: %w", err)
		}
	}
	if i.AuxPath != "" {
		if err := digest.Verify(i.AuxPath, i.AuxDig); err != nil {
			return fmt.Errorf("aux: %w", err)
		}
	}
	return nil
}

// CloneOverlay creates destDir with mkdir (0700) and clonefile's disk.img
// and aux.img into it as two files. It does not clone the image directory.
// Derived from Agoda macOS-vz-kubelet (Apache-2.0) CoW overlays;
// overlays live next to the pod, not in /tmp.
func CloneOverlay(img LocalImage, destDir string) (Overlay, error) {
	return cloneOverlay(img, destDir, nil)
}

// Remove deletes the overlay directory.
func (o Overlay) Remove() error {
	if o.Dir == "" {
		return nil
	}
	return safepath.RemoveAll(o.Dir)
}
