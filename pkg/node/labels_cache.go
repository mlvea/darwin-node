package node

import (
	"sort"
	"strings"
	"time"

	"github.com/mlvea/darwin-node/pkg/image"

	ocidigest "github.com/opencontainers/go-digest"
	corev1 "k8s.io/api/core/v1"
)

const (
	// CacheImageLabelPrefix is the only label prefix darwin-node removes.
	// Other labels, including other cache.darwin.node/ keys, are left as
	// they are.
	CacheImageLabelPrefix = "cache.darwin.node/img-"
	// CacheImageWarm is the value published for a verified digest that is
	// in the LRU window.
	CacheImageWarm = "warm"
	// CacheImageSnapshot is reserved for a future save/restore snapshot
	// pool. This process never writes it, and it does not replace a label
	// that already has this value.
	CacheImageSnapshot = "snapshot"

	// cacheLabelLimit is the number of warm digest labels kept on the node.
	cacheLabelLimit = 16
)

// CacheImageLabelKey is cache.darwin.node/img- plus the first 12 hex
// characters of a sha256 manifest digest.
func CacheImageLabelKey(manifest string) (string, bool) {
	d, err := ocidigest.Parse(strings.TrimSpace(manifest))
	if err != nil || d.Algorithm() != ocidigest.SHA256 {
		return "", false
	}
	enc := d.Encoded()
	if len(enc) < 12 {
		return "", false
	}
	return CacheImageLabelPrefix + enc[:12], true
}

// applyCacheLabels writes warm labels for the 16 most recently verified
// digests and deletes owned labels whose digest is gone or has fallen out
// of that window. A label whose value is snapshot is kept while the
// digest is still verified.
func applyCacheLabels(n *corev1.Node, images []image.VerifiedImage) {
	if n == nil {
		return
	}
	if n.Labels == nil {
		n.Labels = map[string]string{}
	}
	verified := map[string]struct{}{}
	best := map[string]time.Time{}
	for _, img := range images {
		key, ok := CacheImageLabelKey(img.ManifestDigest)
		if !ok {
			continue
		}
		verified[key] = struct{}{}
		if prev, seen := best[key]; !seen || img.ModTime.After(prev) {
			best[key] = img.ModTime
		}
	}
	warm := topWarmKeys(best)
	for k, v := range n.Labels {
		if !strings.HasPrefix(k, CacheImageLabelPrefix) {
			continue
		}
		if _, ok := verified[k]; !ok {
			delete(n.Labels, k)
			continue
		}
		if v == CacheImageSnapshot {
			continue
		}
		if _, ok := warm[k]; !ok {
			delete(n.Labels, k)
		}
	}
	for k := range warm {
		if n.Labels[k] == CacheImageSnapshot {
			continue
		}
		n.Labels[k] = CacheImageWarm
	}
}

func topWarmKeys(best map[string]time.Time) map[string]struct{} {
	type pair struct {
		key string
		mod time.Time
	}
	pairs := make([]pair, 0, len(best))
	for k, mod := range best {
		pairs = append(pairs, pair{k, mod})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if !pairs[i].mod.Equal(pairs[j].mod) {
			return pairs[i].mod.After(pairs[j].mod)
		}
		return pairs[i].key < pairs[j].key
	})
	if len(pairs) > cacheLabelLimit {
		pairs = pairs[:cacheLabelLimit]
	}
	out := make(map[string]struct{}, len(pairs))
	for _, p := range pairs {
		out[p.key] = struct{}{}
	}
	return out
}
