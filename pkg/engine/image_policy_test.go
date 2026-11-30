package engine

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/image"
	"github.com/mlvea/darwin-node/pkg/imagepolicy"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/sidecar"
	"github.com/mlvea/darwin-node/pkg/types"

	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	"oras.land/oras-go/v2/registry/remote"
)

func TestImageSignatureInvalidIsTerminal(t *testing.T) {
	rec := &warnRec{}
	rt := vzNamed{Runtime: fake.New()}
	e, clk := clockedEngine(t, rt, rec)
	puller := &scriptPuller{errs: []error{imagepolicy.Invalid("no cosign signature for sha256:abc")}}
	e.puller = puller
	if err := e.Create(context.Background(), samplePod("sig", "uid-sig"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "sig", corev1.PodFailed)
	if p.Status.Reason != imagepolicy.ReasonInvalid {
		t.Fatalf("reason %q message %q", p.Status.Reason, p.Status.Message)
	}
	if !strings.Contains(p.Status.Message, "no cosign signature") {
		t.Fatalf("message %q", p.Status.Message)
	}
	if !rec.has(imagepolicy.ReasonInvalid) {
		t.Fatal("missing ImageSignatureInvalid warning")
	}
	if clk.armed() {
		t.Fatal("invalid signature armed a backoff timer")
	}
	if puller.Calls() != 1 {
		t.Fatalf("pull calls %d", puller.Calls())
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slot held: %d", e.slots.Used())
	}
}

func TestSignatureFetchErrorIsRetried(t *testing.T) {
	rt := vzNamed{Runtime: fake.New()}
	e, clk := clockedEngine(t, rt, nil)
	puller := &scriptPuller{
		img:  writeTinyImage(t),
		errs: []error{errors.New("fetch image signature for sha256:abc: connection reset by peer")},
	}
	e.puller = puller
	if err := e.Create(context.Background(), samplePod("fetch", "uid-fetch"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	awaitBackoff(t, e, clk, "fetch", 0)
	clk.Advance(time.Second)
	waitPhase(t, e, "default", "fetch", corev1.PodRunning)
	if puller.Calls() != 2 {
		t.Fatalf("pull calls %d, want the signature fetch retried", puller.Calls())
	}
}

func TestNewLoadsImagePolicyAndFailsClosed(t *testing.T) {
	leakcheck.Check(t)
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = "fake"
	cfg.CacheDir = t.TempDir()
	cfg.ImagePolicyPath = filepath.Join(t.TempDir(), "missing.yaml")
	e := New(cfg, slots, fake.New(), sidecar.None{}, event.Nop{}, "10.0.0.1")
	t.Cleanup(func() { _ = e.Close() })
	m := e.puller.(*image.Manager)
	_, err = m.Policy.Decide("ghcr.io/org/macos:v1")
	var pe *imagepolicy.Error
	if !errors.As(err, &pe) || pe.PodReason() != imagepolicy.ReasonDenied {
		t.Fatalf("unreadable policy: %v", err)
	}

	cfg.ImagePolicyPath = filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(cfg.ImagePolicyPath, []byte("defaultAction: deny\nrules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e2 := New(cfg, slots, fake.New(), sidecar.None{}, event.Nop{}, "10.0.0.1")
	t.Cleanup(func() { _ = e2.Close() })
	got, err := e2.puller.(*image.Manager).Policy.Decide("ghcr.io/org/macos:v1")
	if err != nil || got.Action != imagepolicy.ActionDeny {
		t.Fatalf("loaded policy: %+v %v", got, err)
	}
}

type trustPuller struct {
	scriptPuller
	verify error
}

func (p *trustPuller) Authorize(context.Context, string, image.RegistryCreds) error { return nil }

func (p *trustPuller) VerifyCached(context.Context, string, image.RegistryCreds, string) error {
	return p.verify
}

func TestPullNeverRechecksImagePolicy(t *testing.T) {
	e, _ := clockedEngine(t, fake.New(), nil)
	ref := "127.0.0.1:1/team/macos:v1"
	writeCommittedBake(t, image.CacheDir(e.cfg.CacheDir, ref), "DISK")
	e.puller = &trustPuller{verify: imagepolicy.Invalid("cached image has no signed manifest digest")}
	_, err := e.resolveRegistryImage(context.Background(), ref, corev1.PullNever, image.RegistryCreds{})
	var pe *imagepolicy.Error
	if !errors.As(err, &pe) || pe.PodReason() != imagepolicy.ReasonInvalid {
		t.Fatalf("%v", err)
	}
}

type vzSim struct{ *simvz.Runtime }

func (vzSim) Name() types.RuntimeName { return types.RuntimeVZ }

func TestSimVZUnsignedImageDoesNotBoot(t *testing.T) {
	leaks := goleak.IgnoreCurrent()
	before := simFDBefore(t)
	reg := newPodRegistry()
	ref := reg.publish(t, "team/macos", "v1", []byte("unsigned"))
	reg.blobs.reset()
	policy := filepath.Join(t.TempDir(), "policy.yaml")
	name := ref[:strings.LastIndex(ref, ":")]
	body := fmt.Sprintf("defaultAction: deny\nrules:\n  - prefix: %q\n    action: verify\n    keys:\n      - |\n%s", name, podPEM(t))
	if err := os.WriteFile(policy, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	e, rt := policySimEngine(t, policy)
	defer finishSimPod(t, e, "unsigned", before, leaks)
	defer reg.close()
	pod := registryPod("unsigned", "uid-unsigned", ref)
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "unsigned", corev1.PodFailed)
	if p.Status.Reason != imagepolicy.ReasonInvalid {
		t.Fatalf("reason %q message %q", p.Status.Reason, p.Status.Message)
	}
	if e.Slots().Used() != 0 {
		t.Fatalf("slot held: %d", e.Slots().Used())
	}
	if rt.Running() != 0 {
		t.Fatalf("unsigned image started %d VMs", rt.Running())
	}
	if reg.blobs.count() != 0 {
		t.Fatalf("unsigned pod downloaded blobs: %v", reg.blobs.snapshot())
	}
}

func TestSimVZNoPolicyStillBoots(t *testing.T) {
	leaks := goleak.IgnoreCurrent()
	before := simFDBefore(t)
	reg := newPodRegistry()
	ref := reg.publish(t, "team/macos", "v1", []byte("allowed"))
	e, rt := policySimEngine(t, "")
	defer finishSimPod(t, e, "plain", before, leaks)
	defer reg.close()
	if err := e.Create(context.Background(), registryPod("plain", "uid-plain", ref), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "plain", corev1.PodRunning)
	if rt.Running() != 1 {
		t.Fatalf("running %d", rt.Running())
	}
}

func policySimEngine(t *testing.T, policyPath string) (*Engine, *simvz.Runtime) {
	t.Helper()
	leakcheck.Check(t)
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Runtime = "simvz"
	cfg.CacheDir = t.TempDir()
	cfg.AllowNATWorkloads = true
	cfg.AgentReadyTimeout = 20 * time.Second
	cfg.ProbeInterval = time.Hour
	cfg.ImageDiskHeadroom = 1 << 20
	cfg.ImagePolicyPath = policyPath
	inner := simvz.New(simvz.Options{Dir: t.TempDir()})
	e := New(cfg, slots, vzSim{inner}, sidecar.None{}, event.Nop{}, "10.0.0.1")
	return e, inner
}

func registryPod(name, uid, imageRef string) *corev1.Pod {
	pod := samplePod(name, uid)
	pod.Spec.Containers[0].Image = imageRef
	return pod
}

func podPEM(t *testing.T) string {
	t.Helper()
	// The image is unsigned, so this key only has to parse.
	raw := mustEngineP256(t)
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		b.WriteString("        ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func mustEngineP256(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// podRegistry is the slice of casRegistry the pod tests need: blob upload,
// tag resolution, and digest reads. Referrers and unknown paths are 501,
// which signature checks treat as "no referrers".
type podRegistry struct {
	blobs     *podBlobs
	manifests map[string][]byte
	tags      map[string]string
	mtypes    map[string]string
	srv       *httptest.Server
}

type podBlobs struct {
	mu    sync.Mutex
	data  map[string][]byte
	paths []string
}

func newPodRegistry() *podRegistry {
	p := &podRegistry{
		blobs:     &podBlobs{data: map[string][]byte{}},
		manifests: map[string][]byte{},
		tags:      map[string]string{},
		mtypes:    map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", p.serve)
	p.srv = httptest.NewServer(mux)
	return p
}

func (p *podRegistry) close() { p.srv.Close() }

func (p *podRegistry) ref(repo, tag string) string {
	return strings.TrimPrefix(p.srv.URL, "http://") + "/" + repo + ":" + tag
}

func (p *podRegistry) publish(t *testing.T, repo, tag string, disk []byte) string {
	t.Helper()
	client, err := remote.NewRepository(p.ref(repo, ""))
	if err != nil {
		t.Fatal(err)
	}
	client.PlainHTTP = true
	cfgRaw := []byte(`{"os":"darwin","hardwareModelData":"abc","machineIdData":"def","storage":[{"mediatype":"application/vnd.darwin-node.disk.v1","file":"disk.img"},{"mediatype":"application/vnd.darwin-node.aux.v1","file":"aux.img"}]}`)
	cfg := podPushBlob(t, client, image.MediaTypeConfig, "config.json", cfgRaw, nil)
	layers := []ocispec.Descriptor{
		podPushBlob(t, client, image.MediaTypeDisk, "disk.img", disk, nil),
		podPushBlob(t, client, image.MediaTypeAux, "aux.img", []byte("AUX"), nil),
	}
	manifest := ocispec.Manifest{MediaType: ocispec.MediaTypeImageManifest, Config: cfg, Layers: layers}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sum := ocidigest.Digest("sha256:" + podSHA(raw))
	desc := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: sum, Size: int64(len(raw))}
	if err := client.Manifests().PushReference(context.Background(), desc, bytes.NewReader(raw), tag); err != nil {
		t.Fatal(err)
	}
	return p.ref(repo, tag)
}

func podPushBlob(t *testing.T, repo *remote.Repository, mediaType, title string, data []byte, ann map[string]string) ocispec.Descriptor {
	t.Helper()
	desc := ocispec.Descriptor{
		MediaType:   mediaType,
		Digest:      ocidigest.Digest("sha256:" + podSHA(data)),
		Size:        int64(len(data)),
		Annotations: map[string]string{},
	}
	if title != "" {
		desc.Annotations[ocispec.AnnotationTitle] = title
	}
	for k, v := range ann {
		desc.Annotations[k] = v
	}
	if err := repo.Push(context.Background(), desc, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	return desc
}

func podSHA(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var (
	podBlobUpload = regexp.MustCompile(`^/v2/(.+)/blobs/uploads/$`)
	podBlobGet    = regexp.MustCompile(`^/v2/(.+)/blobs/(sha256:[0-9a-f]{64})$`)
	podManifest   = regexp.MustCompile(`^/v2/(.+)/manifests/([^/]+)$`)
	podUploadDone = regexp.MustCompile(`^/v2/.+/blobs/uploads/[a-z0-9-]+$`)
)

func (p *podRegistry) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/v2/":
		w.WriteHeader(http.StatusOK)
	case podBlobUpload.MatchString(path) && r.Method == http.MethodPost:
		w.Header().Set("Location", path+"upload")
		w.WriteHeader(http.StatusAccepted)
	case podUploadDone.MatchString(path) && r.Method == http.MethodPut:
		digest := r.URL.Query().Get("digest")
		body, _ := io.ReadAll(r.Body)
		p.blobs.mu.Lock()
		p.blobs.data[digest] = body
		p.blobs.mu.Unlock()
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)
	case podBlobGet.MatchString(path) && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		p.blobs.mu.Lock()
		p.blobs.paths = append(p.blobs.paths, path)
		body, ok := p.blobs.data[podBlobGet.FindStringSubmatch(path)[2]]
		p.blobs.mu.Unlock()
		if !ok {
			http.Error(w, "blob not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Docker-Content-Digest", podBlobGet.FindStringSubmatch(path)[2])
		_, _ = w.Write(body)
	case podManifest.MatchString(path) && (r.Method == http.MethodPut || r.Method == http.MethodPost):
		parts := podManifest.FindStringSubmatch(path)
		body, _ := io.ReadAll(r.Body)
		sum := podSHA(body)
		p.manifests[parts[1]+"@sha256:"+sum] = body
		p.mtypes[parts[1]+"@sha256:"+sum] = r.Header.Get("Content-Type")
		if !strings.Contains(parts[2], ":") && !strings.HasPrefix(parts[2], "sha256:") {
			p.tags[parts[1]+":"+parts[2]] = sum
		}
		w.Header().Set("Docker-Content-Digest", "sha256:"+sum)
		w.WriteHeader(http.StatusCreated)
	case podManifest.MatchString(path) && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		parts := podManifest.FindStringSubmatch(path)
		ref := parts[2]
		hexDigest := ""
		if strings.HasPrefix(ref, "sha256:") {
			hexDigest = strings.TrimPrefix(ref, "sha256:")
		} else {
			hexDigest = p.tags[parts[1]+":"+ref]
			if hexDigest == "" {
				http.Error(w, "manifest not found", http.StatusNotFound)
				return
			}
		}
		key := parts[1] + "@sha256:" + hexDigest
		body, ok := p.manifests[key]
		if !ok {
			http.Error(w, "manifest not found", http.StatusNotFound)
			return
		}
		ct := p.mtypes[key]
		if ct == "" {
			ct = "application/vnd.oci.image.manifest.v1+json"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Docker-Content-Digest", "sha256:"+podSHA(body))
		_, _ = w.Write(body)
	default:
		http.Error(w, "unsupported", http.StatusNotImplemented)
	}
}

func (b *podBlobs) reset() {
	b.mu.Lock()
	b.paths = nil
	b.mu.Unlock()
}

func (b *podBlobs) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.paths)
}

func (b *podBlobs) snapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.paths))
	copy(out, b.paths)
	return out
}
