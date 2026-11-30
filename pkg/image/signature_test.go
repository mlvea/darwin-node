package image

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mlvea/darwin-node/pkg/imagepolicy"

	ocidigest "github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
)

func TestUnsignedImageIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("unsigned-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	m, root := managed(t, verifyPolicy(t, ref, mustP256(t).pem))

	img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if err == nil {
		t.Fatalf("unsigned image was pulled and cached at %s", img.Dir)
	}
	if policyReason(t, err) != imagepolicy.ReasonInvalid {
		t.Fatalf("reason %s: %v", policyReason(t, err), err)
	}
	if blobs.count() != 0 {
		t.Fatalf("unsigned image downloaded blobs: %v", blobs.snapshot())
	}
	assertNoPartial(t, root)
	assertNoImages(t, root)
}

func TestSignedImagePullsAndRecordsDigest(t *testing.T) {
	for _, kind := range []string{"ecdsa", "ed25519"} {
		t.Run(kind, func(t *testing.T) {
			reg := newCASRegistry()
			defer reg.close()
			disk := []byte("signed-disk-" + kind)
			ref := publishTiny(t, reg, "team/macos", "v1", disk)
			key := newTestKey(t, kind)
			pushCosign(t, reg, ref, key, cosignOpts{subject: true, tag: true})
			m, _ := managed(t, verifyPolicy(t, ref, key.pem))

			img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(img.DiskPath)
			if err != nil || !bytes.Equal(got, disk) {
				t.Fatalf("disk %q err=%v", got, err)
			}
			want, _ := reg.manifestOf(splitRef(ref))
			prov, err := LoadProvenance(img.Dir)
			if err != nil || prov.ManifestDigest != want {
				t.Fatalf("manifest digest %q, want %s (%v)", prov.ManifestDigest, want, err)
			}
		})
	}
}

func TestWrongKeyIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("wrong-key-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	pushCosign(t, reg, ref, newTestKey(t, "ecdsa"), cosignOpts{subject: true, tag: true})
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	m, root := managed(t, verifyPolicy(t, ref, newTestKey(t, "ecdsa").pem))

	_, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonInvalid || !strings.Contains(err.Error(), "trusted key") {
		t.Fatalf("%v", err)
	}
	if blobs.has("sha256:" + sha256Hex(disk)) {
		t.Fatalf("disk blob downloaded: %v", blobs.snapshot())
	}
	assertNoPartial(t, root)
	assertNoImages(t, root)
}

func TestSignatureForDifferentDigestIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("moved-digest-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, ref, key, cosignOpts{
		subject: true,
		tag:     true,
		digest:  "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	})
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	m, root := managed(t, verifyPolicy(t, ref, key.pem))

	_, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonInvalid || !strings.Contains(err.Error(), "manifest") {
		t.Fatalf("%v", err)
	}
	if blobs.has("sha256:" + sha256Hex(disk)) {
		t.Fatalf("disk blob downloaded: %v", blobs.snapshot())
	}
	assertNoImages(t, root)
}

func TestTagMovedAfterSigning(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	key := newTestKey(t, "ecdsa")
	original := []byte("original-signed-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", original)
	pushCosign(t, reg, ref, key, cosignOpts{subject: true, tag: true})
	signedDigest, _ := reg.manifestOf(splitRef(ref))
	policy := verifyPolicy(t, ref, key.pem)

	m, _ := managed(t, policy)
	if _, err := m.Pull(context.Background(), ref, RegistryCreds{}, false); err != nil {
		t.Fatal(err)
	}

	moved := []byte("tag-moved-unsigned-disk")
	publishTiny(t, reg, "team/macos", "v1", moved)
	fresh, root := managed(t, policy)
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	if _, err := fresh.Pull(context.Background(), ref, RegistryCreds{}, true); err == nil {
		t.Fatal("tag moved onto an unsigned manifest and the pull succeeded")
	} else if policyReason(t, err) != imagepolicy.ReasonInvalid {
		t.Fatalf("%v", err)
	}
	if blobs.has("sha256:" + sha256Hex(moved)) {
		t.Fatalf("moved disk downloaded: %v", blobs.snapshot())
	}
	assertNoImages(t, root)

	repo, _ := splitRef(ref)
	host := strings.TrimPrefix(reg.srv.URL, "http://")
	byDigest := host + "/" + repo + "@" + signedDigest
	pinned, _ := managed(t, policy)
	img, err := pinned.Pull(context.Background(), byDigest, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img.DiskPath)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("digest pull disk %q err=%v", got, err)
	}
}

func TestCachedImageAfterKeyRemoved(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	key := newTestKey(t, "ecdsa")
	disk := []byte("cached-signed-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	pushCosign(t, reg, ref, key, cosignOpts{subject: true, tag: true})
	root := t.TempDir()
	m := NewManager(root)
	m.DiskHeadroom = 1 << 20
	m.Policy = verifyPolicy(t, ref, key.pem)
	img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}

	rotated := NewManager(root)
	rotated.DiskHeadroom = 1 << 20
	rotated.Policy = verifyPolicy(t, ref, newTestKey(t, "ecdsa").pem)
	_, err = rotated.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonInvalid {
		t.Fatalf("%v", err)
	}
	if _, err := LoadCommitted(img.Dir); err != nil {
		t.Fatalf("key rotation deleted the committed cache: %v", err)
	}
	assertNoPartial(t, root)
}

func TestNoPolicyPullsUnsignedAndRecordsDigest(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("unsigned-but-allowed")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	m, _ := managed(t, nil)
	img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img.DiskPath)
	if err != nil || !bytes.Equal(got, disk) {
		t.Fatalf("disk %q err=%v", got, err)
	}
	want, _ := reg.manifestOf(splitRef(ref))
	prov, err := LoadProvenance(img.Dir)
	if err != nil || prov.ManifestDigest != want || want == "" {
		t.Fatalf("manifest digest %q, want %s (%v)", prov.ManifestDigest, want, err)
	}
}

func TestCachedImageWithoutRecordedDigestIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("old-cache-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	root := t.TempDir()
	m := NewManager(root)
	m.DiskHeadroom = 1 << 20
	img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	prov, err := LoadProvenance(img.Dir)
	if err != nil || prov.ManifestDigest == "" {
		t.Fatalf("no-policy pull did not record a digest: %+v %v", prov, err)
	}
	prov.ManifestDigest = ""
	if err := WriteProvenance(img.Dir, prov); err != nil {
		t.Fatal(err)
	}

	locked := NewManager(root)
	locked.DiskHeadroom = 1 << 20
	locked.Policy = verifyPolicy(t, ref, mustP256(t).pem)
	_, err = locked.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonInvalid || !strings.Contains(err.Error(), "no signed manifest digest") {
		t.Fatalf("%v", err)
	}
	if _, err := LoadCommitted(img.Dir); err != nil {
		t.Fatalf("denied cache hit removed the image: %v", err)
	}
	assertNoPartial(t, root)
}

func TestDeltaTargetUnsignedIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	baseDisk := patternDisk(1<<20, 3)
	baseRef, _ := publishBase(t, reg, "team/base", "v1", baseDisk)
	targetDisk := append([]byte(nil), baseDisk...)
	copy(targetDisk[1<<16:], []byte("delta-target-unsigned"))
	deltaRef := publishDelta(t, reg, "team/macos", "v2", baseRef, baseDisk, targetDisk)
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	// The base repository matches no rule and the default is allow, so a
	// check that only verified the base would still pull this target.
	m, root := managed(t, verifyPolicy(t, deltaRef, mustP256(t).pem))

	_, err := m.Pull(context.Background(), deltaRef, RegistryCreds{}, false)
	if err == nil {
		t.Fatal("unsigned delta target was pulled")
	}
	if policyReason(t, err) != imagepolicy.ReasonInvalid {
		t.Fatalf("%v", err)
	}
	if blobs.count() != 0 {
		t.Fatalf("delta verification ran after blobs were downloaded: %v", blobs.snapshot())
	}
	assertNoPartial(t, root)
	assertNoImages(t, root)
}

func TestSignedDeltaTargetAllowsUnsignedBase(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	baseDisk := patternDisk(1<<20, 9)
	baseRef, _ := publishBase(t, reg, "team/base", "v1", baseDisk)
	targetDisk := append([]byte(nil), baseDisk...)
	copy(targetDisk[1<<16:], []byte("delta-target-signed"))
	deltaRef := publishDelta(t, reg, "team/macos", "v2", baseRef, baseDisk, targetDisk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, deltaRef, key, cosignOpts{subject: true, tag: true})
	m, _ := managed(t, verifyPolicy(t, deltaRef, key.pem))

	img, err := m.Pull(context.Background(), deltaRef, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img.DiskPath)
	if err != nil || !bytes.Equal(got, targetDisk) {
		t.Fatalf("patched disk mismatch (%v)", err)
	}
	want, _ := reg.manifestOf(splitRef(deltaRef))
	prov, err := LoadProvenance(img.Dir)
	if err != nil || prov.ManifestDigest != want {
		t.Fatalf("delta provenance digest %q, want target %s (%v)", prov.ManifestDigest, want, err)
	}
}

func TestReferrersOnlySignature(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("referrers-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, ref, key, cosignOpts{subject: true, tag: false})
	m, _ := managed(t, verifyPolicy(t, ref, key.pem))
	img, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img.DiskPath)
	if err != nil || !bytes.Equal(got, disk) {
		t.Fatalf("disk %q err=%v", got, err)
	}
}

func TestSigTagDoesNotNeedReferrers(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("tag-scheme-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, ref, key, cosignOpts{subject: false, tag: true})
	var hits int
	reg.onReferrers = func() { hits++ }
	m, _ := managed(t, verifyPolicy(t, ref, key.pem))
	if _, err := m.Pull(context.Background(), ref, RegistryCreds{}, false); err != nil {
		t.Fatal(err)
	}
	if hits != 0 {
		t.Fatalf("referrers API was called %d times after a valid .sig tag", hits)
	}
}

func TestSignatureTransportErrorIsRetryable(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("transport-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, ref, key, cosignOpts{subject: false, tag: true})
	reg.manifestHook = func(repo, reference string, w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(reference, ".sig") {
			return false
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("response writer cannot hijack")
			return false
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return false
		}
		conn.Close()
		return true
	}
	m, root := managed(t, verifyPolicy(t, ref, key.pem))
	_, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	assertRetryable(t, err)
	assertNoImages(t, root)
	assertNoPartial(t, root)
}

func TestUnmatchedRefIsDenied(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("unmatched-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	m, root := managed(t, mustPolicy(t, "defaultAction: deny\nrules: []\n"))
	_, err := m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonDenied {
		t.Fatalf("%v", err)
	}
	if blobs.count() != 0 {
		t.Fatalf("denied image downloaded blobs: %v", blobs.snapshot())
	}
	assertNoImages(t, root)
}

func TestRequireDigestRejectsSignedTag(t *testing.T) {
	reg := newCASRegistry()
	defer reg.close()
	disk := []byte("digest-required-disk")
	ref := publishTiny(t, reg, "team/macos", "v1", disk)
	key := newTestKey(t, "ecdsa")
	pushCosign(t, reg, ref, key, cosignOpts{subject: true, tag: true})
	name, err := imagepolicy.Repository(ref)
	if err != nil {
		t.Fatal(err)
	}
	policy := mustPolicy(t, fmt.Sprintf(`
defaultAction: deny
rules:
  - prefix: %s
    action: verify
    requireDigest: true
    keys:
      - |
%s`, name, pemYAML(key.pem)))
	blobs := &blobLog{}
	reg.onBlob = blobs.add
	m, _ := managed(t, policy)
	_, err = m.Pull(context.Background(), ref, RegistryCreds{}, false)
	if policyReason(t, err) != imagepolicy.ReasonDenied || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("%v", err)
	}
	if blobs.count() != 0 {
		t.Fatalf("tag ref downloaded blobs: %v", blobs.snapshot())
	}

	repo, _ := splitRef(ref)
	dgst, _ := reg.manifestOf(repo, refTag(ref))
	host := strings.TrimPrefix(reg.srv.URL, "http://")
	byDigest := host + "/" + repo + "@" + dgst
	ok, _ := managed(t, policy)
	img, err := ok.Pull(context.Background(), byDigest, RegistryCreds{}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img.DiskPath)
	if err != nil || !bytes.Equal(got, disk) {
		t.Fatalf("digest pull disk %q err=%v", got, err)
	}
}

type testKey struct {
	sign func([]byte) []byte
	pem  []byte
}

func newTestKey(t *testing.T, kind string) testKey {
	t.Helper()
	switch kind {
	case "ed25519":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := marshalPublic(pub)
		if err != nil {
			t.Fatal(err)
		}
		return testKey{pem: der, sign: func(payload []byte) []byte {
			return ed25519.Sign(priv, payload)
		}}
	default:
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := marshalPublic(&key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		return testKey{pem: der, sign: func(payload []byte) []byte {
			sum := sha256.Sum256(payload)
			sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
			if err != nil {
				t.Fatalf("sign: %v", err)
			}
			return sig
		}}
	}
}

func mustP256(t *testing.T) testKey { return newTestKey(t, "ecdsa") }

func marshalPublic(key crypto.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

type cosignOpts struct {
	subject bool
	tag     bool
	digest  string
	repo    string
}

func pushCosign(t *testing.T, reg *casRegistry, imageRef string, key testKey, opts cosignOpts) {
	t.Helper()
	repoName, tag := splitRef(imageRef)
	dgst, manBody := reg.manifestOf(repoName, tag)
	if dgst == "" || len(manBody) == 0 {
		t.Fatalf("image %s has no manifest", imageRef)
	}
	claimDigest := opts.digest
	if claimDigest == "" {
		claimDigest = dgst
	}
	claimRepo := opts.repo
	if claimRepo == "" {
		var err error
		claimRepo, err = imagepolicy.Repository(imageRef)
		if err != nil {
			t.Fatal(err)
		}
	}
	rawPayload, err := json.Marshal(map[string]any{
		"critical": map[string]any{
			"identity": map[string]string{"docker-reference": claimRepo},
			"image":    map[string]string{"docker-manifest-digest": claimDigest},
			"type":     imagepolicy.SimpleSigningType,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := registryClient(t, reg, repoName)
	cfg := pushBlob(t, client, cosignArtifactType, "", []byte("{}"), nil)
	layer := pushBlob(t, client, cosignSimpleMediaType, "signature", rawPayload, map[string]string{
		cosignSignatureAnnotation: base64.StdEncoding.EncodeToString(key.sign(rawPayload)),
	})
	manifest := ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: cosignArtifactType,
		Config:       cfg,
		Layers:       []ocispec.Descriptor{layer},
	}
	if opts.subject {
		manifest.Subject = &ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    ocidigest.Digest(dgst),
			Size:      int64(len(manBody)),
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sum := ocidigest.Digest("sha256:" + sha256Hex(raw))
	reference := sum.String()
	if opts.tag {
		reference = strings.Replace(dgst, ":", "-", 1) + ".sig"
	}
	desc := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: sum, Size: int64(len(raw))}
	if err := client.Manifests().PushReference(context.Background(), desc, bytes.NewReader(raw), reference); err != nil {
		t.Fatalf("push signature: %v", err)
	}
}

func registryClient(t *testing.T, reg *casRegistry, repoName string) *remote.Repository {
	t.Helper()
	repo, err := remote.NewRepository(reg.refFor(repoName, ""))
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	return repo
}

func publishTiny(t *testing.T, reg *casRegistry, repo, tag string, disk []byte) string {
	t.Helper()
	ref := reg.refFor(repo, tag)
	pushArtifact(t, reg, ref, testConfigJSON(t, tag), []layerSpec{
		{mediaType: MediaTypeDisk, title: "disk.img", data: disk},
		{mediaType: MediaTypeAux, title: "aux.img", data: []byte("AUX")},
	})
	return ref
}

func managed(t *testing.T, policy *imagepolicy.Policy) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	m := NewManager(root)
	m.DiskHeadroom = 1 << 20
	m.Policy = policy
	return m, root
}

func verifyPolicy(t *testing.T, ref string, pubs ...[]byte) *imagepolicy.Policy {
	t.Helper()
	name, err := imagepolicy.Repository(ref)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "defaultAction: allow\nrules:\n  - prefix: %q\n    action: verify\n    keys:\n", name)
	for _, pub := range pubs {
		b.WriteString("      - |\n")
		b.WriteString(pemYAML(pub))
	}
	return mustPolicy(t, b.String())
}

func mustPolicy(t *testing.T, body string) *imagepolicy.Policy {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := imagepolicy.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func pemYAML(raw []byte) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		b.WriteString("        ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func splitRef(ref string) (repo, tag string) {
	rest := ref[strings.Index(ref, "/")+1:]
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		return rest[:i], rest[i+1:]
	}
	return rest, ""
}

func refTag(ref string) string {
	_, tag := splitRef(ref)
	return tag
}

func policyReason(t *testing.T, err error) string {
	t.Helper()
	var pe *imagepolicy.Error
	if !errors.As(err, &pe) {
		t.Fatalf("error %v, want an image policy error", err)
	}
	if !pe.Permanent() {
		t.Fatalf("policy error is not permanent: %v", err)
	}
	return pe.PodReason()
}

func assertRetryable(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected a registry error")
	}
	var pe *imagepolicy.Error
	if errors.As(err, &pe) {
		t.Fatalf("transport failure was a terminal policy error: %v", err)
	}
	var perm interface{ Permanent() bool }
	if errors.As(err, &perm) && perm.Permanent() {
		t.Fatalf("transport failure was permanent: %v", err)
	}
	msg := strings.ToLower(err.Error())
	for _, phrase := range []string{"unauthorized", "forbidden", "invalid image", "invalid reference", "exceeds limit", "no disk.img"} {
		if strings.Contains(msg, phrase) {
			t.Fatalf("retryable error contains %q: %v", phrase, err)
		}
	}
}

func assertNoPartial(t *testing.T, root string) {
	t.Helper()
	assertDirEmpty(t, filepath.Join(root, "image-partial"))
}

func assertNoImages(t *testing.T, root string) {
	t.Helper()
	assertDirEmpty(t, filepath.Join(root, "images"))
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s left %d entries", dir, len(entries))
	}
}

type blobLog struct {
	mu    sync.Mutex
	paths []string
}

func (b *blobLog) add(r *http.Request) {
	b.mu.Lock()
	b.paths = append(b.paths, r.URL.Path)
	b.mu.Unlock()
}

func (b *blobLog) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.paths)
}

func (b *blobLog) has(sub string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.paths {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}

func (b *blobLog) snapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.paths))
	copy(out, b.paths)
	return out
}
