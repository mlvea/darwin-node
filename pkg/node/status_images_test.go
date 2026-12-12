package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/image"

	corev1 "k8s.io/api/core/v1"
)

func TestStatusImagesNamesAndSizeOrder(t *testing.T) {
	root := t.TempDir()
	const (
		smallDig = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		bigDig   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)
	commitNodeImage(t, root, "ghcr.io/example/macos:small", smallDig, 4, time.Unix(50, 0))
	commitNodeImage(t, root, "ghcr.io/example/macos:big", bigDig, 40, time.Unix(10, 0))

	n := applyCache(t, root)
	if len(n.Status.Images) != 2 {
		t.Fatalf("images %+v", n.Status.Images)
	}
	if n.Status.Images[0].SizeBytes != 40 || n.Status.Images[1].SizeBytes != 4 {
		t.Fatalf("order %+v, want larger disk first", n.Status.Images)
	}
	big := n.Status.Images[0]
	if big.Names[0] != "ghcr.io/example/macos:big" {
		t.Fatalf("pulled ref %+v", big.Names)
	}
	if len(big.Names) != 2 || big.Names[1] != "ghcr.io/example/macos@"+bigDig {
		t.Fatalf("digest name %+v", big.Names)
	}
}

func TestStatusImagesPreferNewerWhenSizeTiesAndCapAt50(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 51; i++ {
		ref := "ghcr.io/example/macos:n" + itoa(i)
		// Distinct digests, identical 8-byte disks. Newer index is more recent.
		dig := "sha256:" + hexByte(byte(i)) + "00000000000000000000000000000000000000000000000000000000000000"
		commitNodeImage(t, root, ref, dig[:7+64], 8, time.Unix(int64(i), 0))
	}
	// One older image that is larger must stay, and it sorts first.
	commitNodeImage(t, root, "ghcr.io/example/macos:huge",
		"sha256:abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd",
		80, time.Unix(1, 0))

	n := applyCache(t, root)
	if len(n.Status.Images) != 50 {
		t.Fatalf("len %d, want kubelet nodeStatusMaxImages 50", len(n.Status.Images))
	}
	if n.Status.Images[0].SizeBytes != 80 || n.Status.Images[0].Names[0] != "ghcr.io/example/macos:huge" {
		t.Fatalf("first %+v, want the larger image", n.Status.Images[0])
	}
	// The oldest equal-size image (n0) loses the cap. The newest (n50) stays.
	if hasImageRef(n.Status.Images, "ghcr.io/example/macos:n0") {
		t.Fatal("oldest equal-size image was kept past the cap")
	}
	if !hasImageRef(n.Status.Images, "ghcr.io/example/macos:n50") {
		t.Fatal("newest equal-size image was dropped")
	}
}

func TestStatusImagesRefreshWhenPullCompletesAndGCEvicts(t *testing.T) {
	root := t.TempDir()
	inv := cacheInv(root)
	n := &corev1.Node{}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if len(n.Status.Images) != 0 {
		t.Fatalf("empty cache published %+v", n.Status.Images)
	}
	const (
		ref = "ghcr.io/example/macos:pulled"
		dig = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	)
	dir := commitNodeImage(t, root, ref, dig, 16, time.Unix(20, 0))
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if !hasImageRef(n.Status.Images, ref) {
		t.Fatalf("pull did not show up in Status.Images: %+v", n.Status.Images)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if hasImageRef(n.Status.Images, ref) {
		t.Fatalf("evicted image still in Status.Images: %+v", n.Status.Images)
	}
}

func TestNodeSnapshotRefreshesImagesAfterPullAndEvict(t *testing.T) {
	root := t.TempDir()
	p := NewStatusProvider(healthyInv())
	p.CacheDir = root
	const (
		ref = "ghcr.io/example/macos:snap"
		dig = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	)
	n := p.nodeSnapshot()
	if hasImageRef(n.Status.Images, ref) {
		t.Fatalf("image present before pull: %+v", n.Status.Images)
	}
	dir := commitNodeImage(t, root, ref, dig, 12, time.Unix(30, 0))
	n = p.nodeSnapshot()
	if !hasImageRef(n.Status.Images, ref) {
		t.Fatalf("snapshot missed the pull: %+v", n.Status.Images)
	}
	key, ok := CacheImageLabelKey(dig)
	if !ok || n.Labels[key] != CacheImageWarm {
		t.Fatalf("warm label %s=%q", key, n.Labels[key])
	}
	if n.Labels[LabelOS] != "macos" || n.Labels[corev1.LabelOSStable] != "darwin" {
		t.Fatalf("shape labels %+v", n.Labels)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	n = p.nodeSnapshot()
	if hasImageRef(n.Status.Images, ref) {
		t.Fatalf("snapshot kept an evicted image: %+v", n.Status.Images)
	}
	if _, ok := n.Labels[key]; ok {
		t.Fatal("snapshot kept the evicted warm label")
	}
}

func applyCache(t *testing.T, root string) *corev1.Node {
	t.Helper()
	n := &corev1.Node{}
	if err := Apply(context.Background(), n, cacheInv(root)); err != nil {
		t.Fatal(err)
	}
	return n
}

func cacheInv(root string) Inventory {
	inv := healthyInv()
	inv.CacheRoot = root
	inv.Cfg.CacheDir = root
	return inv
}

func hasImageRef(images []corev1.ContainerImage, ref string) bool {
	for _, img := range images {
		for _, name := range img.Names {
			if name == ref {
				return true
			}
		}
	}
	return false
}

func commitNodeImage(t *testing.T, root, ref, manifest string, size int, mod time.Time) string {
	t.Helper()
	dir := image.CacheDir(root, ref)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	disk := make([]byte, size)
	if err := os.WriteFile(filepath.Join(dir, "disk.img"), disk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, image.RefFile), []byte(ref+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := image.WriteProvenance(dir, image.Provenance{
		Files:          map[string]string{},
		Sizes:          map[string]int64{"disk.img": int64(size)},
		ManifestDigest: manifest,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, image.ProvenanceFile), mod, mod); err != nil {
		t.Fatal(err)
	}
	return dir
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func hexByte(b byte) string {
	const hex = "0123456789abcdef"
	return string([]byte{hex[b>>4], hex[b&0x0f]})
}
