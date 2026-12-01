package image

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mlvea/darwin-node/pkg/imagepolicy"

	ocidigest "github.com/opencontainers/go-digest"
)

// VerifiedImage is one committed cache entry the scheduler can treat as
// local. Provenance.json is written only after a pull has verified the
// files, so this list does not hash disk.img again. A directory without
// a sha256 manifest digest, a pulled ref, or a disk.img whose size matches
// the recorded size is left out.
type VerifiedImage struct {
	// Ref is the reference that was pulled (image.ref).
	Ref string
	// Repository is Ref with the tag or digest removed.
	Repository string
	// ManifestDigest is the OCI manifest digest, sha256:<hex>.
	ManifestDigest string
	// SizeBytes is the on-disk size of disk.img.
	SizeBytes int64
	// ModTime is when the pull finished (provenance.json mtime).
	ModTime time.Time
}

// ListVerified returns verified images under cacheRoot. A missing images
// directory is an empty list. One bad directory does not fail the rest.
// Callers re-read after a pull or a GC eviction; nothing here is cached.
func ListVerified(cacheRoot string) ([]VerifiedImage, error) {
	cached, err := ListCached(cacheRoot)
	if err != nil {
		return nil, err
	}
	out := make([]VerifiedImage, 0, len(cached))
	for _, c := range cached {
		img, ok := verifyCached(c)
		if !ok {
			continue
		}
		out = append(out, img)
	}
	return out, nil
}

func verifyCached(c Cached) (VerifiedImage, bool) {
	ref := strings.TrimSpace(c.Ref)
	if ref == "" {
		return VerifiedImage{}, false
	}
	prov, err := LoadProvenance(c.Dir)
	if err != nil {
		return VerifiedImage{}, false
	}
	manifest, ok := sha256Manifest(prov.ManifestDigest)
	if !ok {
		return VerifiedImage{}, false
	}
	disk := filepath.Join(c.Dir, "disk.img")
	info, err := os.Lstat(disk)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return VerifiedImage{}, false
	}
	if want := prov.Sizes["disk.img"]; want > 0 && info.Size() != want {
		return VerifiedImage{}, false
	}
	repo, err := imagepolicy.Repository(ref)
	if err != nil {
		repo = ""
	}
	mod := c.ModTime
	if st, err := os.Lstat(filepath.Join(c.Dir, ProvenanceFile)); err == nil && st.Mode().IsRegular() {
		mod = st.ModTime()
	}
	return VerifiedImage{
		Ref:            ref,
		Repository:     repo,
		ManifestDigest: manifest,
		SizeBytes:      info.Size(),
		ModTime:        mod,
	}, true
}

func sha256Manifest(s string) (string, bool) {
	d, err := ocidigest.Parse(strings.TrimSpace(s))
	if err != nil || d.Algorithm() != ocidigest.SHA256 {
		return "", false
	}
	if len(d.Encoded()) != 64 {
		return "", false
	}
	return d.String(), true
}
