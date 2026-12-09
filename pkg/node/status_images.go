package node

import (
	"sort"
	"strings"

	"github.com/mlvea/darwin-node/pkg/image"

	corev1 "k8s.io/api/core/v1"
)

// nodeStatusMaxImages matches kubelet's nodeStatusMaxImages. ImageLocality
// only sees what is published here; virtual-kubelet leaves the field nil.
const nodeStatusMaxImages = 50

// applyImageStatus fills Status.Images from the verified cache. The list is
// ordered by disk size, then by pull recency, and capped at
// nodeStatusMaxImages. A cache read error leaves whatever Images and
// cache labels the node object already had.
func applyImageStatus(n *corev1.Node, inv Inventory) {
	if n == nil || strings.TrimSpace(inv.CacheRoot) == "" {
		return
	}
	list, err := image.ListVerified(inv.CacheRoot)
	if err != nil {
		return
	}
	n.Status.Images = containerImages(list)
	applyCacheLabels(n, list)
}

func containerImages(list []image.VerifiedImage) []corev1.ContainerImage {
	sorted := append([]image.VerifiedImage(nil), list...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].SizeBytes != sorted[j].SizeBytes {
			return sorted[i].SizeBytes > sorted[j].SizeBytes
		}
		if !sorted[i].ModTime.Equal(sorted[j].ModTime) {
			return sorted[i].ModTime.After(sorted[j].ModTime)
		}
		return sorted[i].Ref < sorted[j].Ref
	})
	if len(sorted) > nodeStatusMaxImages {
		sorted = sorted[:nodeStatusMaxImages]
	}
	out := make([]corev1.ContainerImage, 0, len(sorted))
	for _, img := range sorted {
		names := imageNames(img)
		if len(names) == 0 {
			continue
		}
		out = append(out, corev1.ContainerImage{
			Names:     names,
			SizeBytes: img.SizeBytes,
		})
	}
	return out
}

func imageNames(img image.VerifiedImage) []string {
	ref := strings.TrimSpace(img.Ref)
	if ref == "" {
		return nil
	}
	names := []string{ref}
	if img.Repository != "" && img.ManifestDigest != "" {
		digested := img.Repository + "@" + img.ManifestDigest
		if digested != ref {
			names = append(names, digested)
		}
	}
	return names
}
