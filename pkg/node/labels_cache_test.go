package node

import (
	"context"
	"os"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCacheLabelsTop16LRUWarmOnly(t *testing.T) {
	root := t.TempDir()
	var newest string
	var oldest string
	for i := 0; i < 17; i++ {
		ref := "ghcr.io/example/macos:c" + itoa(i)
		dig := "sha256:" + hexByte(byte(i+1)) + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		commitNodeImage(t, root, ref, dig[:7+64], 8, time.Unix(int64(100+i), 0))
		if i == 0 {
			oldest = dig[:7+64]
		}
		if i == 16 {
			newest = dig[:7+64]
		}
	}
	n := &corev1.Node{ObjectMeta: objectMeta(map[string]string{
		"topology.kubernetes.io/zone":        "a",
		"cache.darwin.node/keep":             "yes",
		"cache.darwin.node/img-deadbeefdead": "warm",
	})}
	if err := Apply(context.Background(), n, cacheInv(root)); err != nil {
		t.Fatal(err)
	}
	if n.Labels["topology.kubernetes.io/zone"] != "a" || n.Labels["cache.darwin.node/keep"] != "yes" {
		t.Fatalf("unowned labels changed: %+v", n.Labels)
	}
	if _, ok := n.Labels["cache.darwin.node/img-deadbeefdead"]; ok {
		t.Fatal("evicted img- label was kept")
	}
	warm := 0
	for k, v := range n.Labels {
		if len(k) >= len(CacheImageLabelPrefix) && k[:len(CacheImageLabelPrefix)] == CacheImageLabelPrefix {
			if v != CacheImageWarm {
				t.Fatalf("label %s=%s, want %s", k, v, CacheImageWarm)
			}
			warm++
		}
	}
	if warm != 16 {
		t.Fatalf("warm labels %d, want 16", warm)
	}
	newKey, ok := CacheImageLabelKey(newest)
	if !ok {
		t.Fatal("newest key")
	}
	oldKey, ok := CacheImageLabelKey(oldest)
	if !ok {
		t.Fatal("oldest key")
	}
	if n.Labels[newKey] != CacheImageWarm {
		t.Fatalf("newest %s missing", newKey)
	}
	if _, ok := n.Labels[oldKey]; ok {
		t.Fatalf("oldest %s was labeled", oldKey)
	}
	for _, v := range n.Labels {
		if v == CacheImageSnapshot {
			t.Fatal("snapshot value was published")
		}
	}
}

func TestCacheLabelKeepsSnapshotAndDropsOnEvict(t *testing.T) {
	root := t.TempDir()
	const dig = "sha256:abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	dir := commitNodeImage(t, root, "ghcr.io/example/macos:snap", dig, 8, time.Unix(5, 0))
	key, ok := CacheImageLabelKey(dig)
	if !ok {
		t.Fatal("key")
	}
	n := &corev1.Node{ObjectMeta: objectMeta(map[string]string{key: CacheImageSnapshot})}
	inv := cacheInv(root)
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if n.Labels[key] != CacheImageSnapshot {
		t.Fatalf("snapshot label became %q", n.Labels[key])
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := Apply(context.Background(), n, inv); err != nil {
		t.Fatal(err)
	}
	if _, ok := n.Labels[key]; ok {
		t.Fatal("evicted snapshot label was kept")
	}
}

func objectMeta(m map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Labels: m}
}
