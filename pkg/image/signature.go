package image

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/mlvea/darwin-node/pkg/imagepolicy"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// Keyed verification uses the standard library. sigstore-go and cosign pull
// Fulcio, Rekor, and TUF, which this offline check does not use. Keyless
// certificates and transparency logs are out of scope.

const (
	cosignSignatureAnnotation = "dev.cosignproject.cosign/signature"
	cosignSimpleMediaType     = "application/vnd.dev.cosign.simplesigning.v1+json"
	cosignArtifactType        = "application/vnd.dev.cosign.artifact.sig.v1+json"

	maxSigManifest = 1 << 20
	maxSigPayload  = 256 << 10
	maxReferrers   = 8
)

// permanentPull is a pull failure that must not be retried. It is not an
// image-policy error; those carry their own pod reason.
type permanentPull struct{ error }

func (permanentPull) Permanent() bool { return true }

func (e permanentPull) Unwrap() error { return e.error }

var errTooLarge = errors.New("too large")

// pinVerifiedDigest resolves ref and, when a policy is set, checks that
// digest before any layer is copied. The returned digest is what Copy
// must fetch. An empty digest means no policy is configured and the tag
// may be copied as before.
func (m *Manager) pinVerifiedDigest(ctx context.Context, repo *remote.Repository, ref string, creds RegistryCreds) (string, error) {
	if m == nil || m.Policy == nil {
		return "", nil
	}
	desc, rc, err := repo.FetchReference(ctx, repo.Reference.Reference)
	if rc != nil {
		_, _ = io.Copy(io.Discard, rc)
		rc.Close()
	}
	if err != nil {
		return "", err
	}
	if desc.Digest == "" {
		return "", imagepolicy.Invalid("image %s has no manifest digest to verify", ref)
	}
	if err := m.enforceSignature(ctx, ref, creds, desc.Digest.String()); err != nil {
		return "", err
	}
	return desc.Digest.String(), nil
}

// enforceSignature applies the policy to one resolved manifest digest.
// A nil policy allows the image. Allow does not fetch a signature. Deny
// and a tag-only ref under requireDigest fail before any signature fetch.
func (m *Manager) enforceSignature(ctx context.Context, ref string, creds RegistryCreds, manifestDigest string) error {
	if m == nil || m.Policy == nil {
		return nil
	}
	decision, err := m.Policy.Decide(ref)
	if err != nil {
		return err
	}
	switch decision.Action {
	case imagepolicy.ActionAllow:
		return nil
	case imagepolicy.ActionDeny:
		return imagepolicy.Denied("image policy denied %s", ref)
	case imagepolicy.ActionVerify:
		if decision.RequireDigest && !imagepolicy.Digested(ref) {
			return imagepolicy.Denied("image policy requires a digest for %s", ref)
		}
		if manifestDigest == "" {
			return imagepolicy.Invalid("image %s has no manifest digest to verify", ref)
		}
		return m.verifyDigest(ctx, ref, creds, manifestDigest, decision.Keys)
	default:
		return imagepolicy.Denied("image policy denied %s", ref)
	}
}

// VerifyCached re-checks the manifest digest recorded when the image was
// pulled. A cache hit must not boot a digest the current policy rejects,
// including after a key is removed. A nil policy does not contact the
// registry. The committed cache is left in place.
func (m *Manager) VerifyCached(ctx context.Context, ref string, creds RegistryCreds, dir string) error {
	if m == nil || m.Policy == nil {
		return nil
	}
	decision, err := m.Policy.Decide(ref)
	if err != nil {
		return err
	}
	switch decision.Action {
	case imagepolicy.ActionAllow:
		return nil
	case imagepolicy.ActionDeny:
		return imagepolicy.Denied("image policy denied %s", ref)
	case imagepolicy.ActionVerify:
		if decision.RequireDigest && !imagepolicy.Digested(ref) {
			return imagepolicy.Denied("image policy requires a digest for %s", ref)
		}
		prov, err := LoadProvenance(dir)
		if err != nil || prov.ManifestDigest == "" {
			return imagepolicy.Invalid("cached image %s has no signed manifest digest", ref)
		}
		return m.verifyDigest(ctx, ref, creds, prov.ManifestDigest, decision.Keys)
	default:
		return imagepolicy.Denied("image policy denied %s", ref)
	}
}

type sigOutcome struct {
	ok        bool
	invalid   error
	transport error
}

func (m *Manager) verifyDigest(ctx context.Context, ref string, creds RegistryCreds, manifestDigest string, keys []crypto.PublicKey) error {
	dgst, err := digest.Parse(manifestDigest)
	if err != nil || dgst.Algorithm() != digest.SHA256 {
		return imagepolicy.Invalid("manifest digest %q is not sha256", manifestDigest)
	}
	repo, err := m.repository(ref, creds)
	if err != nil {
		return err
	}
	name, err := imagepolicy.Repository(ref)
	if err != nil {
		return fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	tag := m.fetchSigTag(ctx, repo, name, dgst, keys)
	if tag.ok {
		return nil
	}
	if tag.invalid != nil {
		return tag.invalid
	}
	referrers := m.fetchReferrers(ctx, repo, name, dgst, keys)
	if referrers.ok {
		return nil
	}
	if referrers.invalid != nil {
		return referrers.invalid
	}
	if tag.transport != nil {
		return tag.transport
	}
	if referrers.transport != nil {
		return referrers.transport
	}
	return imagepolicy.Invalid("no cosign signature for %s", dgst)
}

func cosignTag(dgst digest.Digest) string {
	return strings.Replace(dgst.String(), ":", "-", 1) + ".sig"
}

func (m *Manager) fetchSigTag(ctx context.Context, repo *remote.Repository, name string, dgst digest.Digest, keys []crypto.PublicKey) sigOutcome {
	_, rc, err := repo.FetchReference(ctx, cosignTag(dgst))
	if err != nil {
		if errors.Is(err, errdef.ErrNotFound) {
			return sigOutcome{}
		}
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	defer rc.Close()
	body, err := readLimited(rc, maxSigManifest)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return sigOutcome{invalid: imagepolicy.Invalid("signature manifest for %s is too large", dgst)}
		}
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	return m.verifySigManifest(ctx, repo, name, dgst.String(), body, true, keys)
}

func (m *Manager) fetchReferrers(ctx context.Context, repo *remote.Repository, name string, dgst digest.Digest, keys []crypto.PublicKey) sigOutcome {
	endpoint, err := referrersURL(repo, dgst.String())
	if err != nil {
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	reqCtx := auth.AppendRepositoryScope(ctx, repo.Reference, auth.ActionPull)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	req.Header.Set("Accept", ocispec.MediaTypeImageIndex)
	resp, err := doRegistry(repo, req)
	if err != nil {
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		// The registry has no referrers API. That is absence, not a
		// transport failure, or every policy pull would retry.
		return sigOutcome{}
	case http.StatusUnauthorized:
		return sigOutcome{transport: errors.New("image signature: unauthorized")}
	case http.StatusForbidden:
		return sigOutcome{transport: errors.New("image signature: forbidden")}
	default:
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: registry status %d", dgst, resp.StatusCode)}
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != ocispec.MediaTypeImageIndex {
		return sigOutcome{}
	}
	body, err := readLimited(resp.Body, maxSigManifest)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return sigOutcome{invalid: imagepolicy.Invalid("signature referrers for %s are too large", dgst)}
		}
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: %w", dgst, err)}
	}
	var index struct {
		Manifests []ocispec.Descriptor `json:"manifests"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return sigOutcome{transport: fmt.Errorf("fetch image signature for %s: referrers response could not be read", dgst)}
	}
	if len(index.Manifests) > maxReferrers {
		index.Manifests = index.Manifests[:maxReferrers]
	}
	var transport error
	for _, desc := range index.Manifests {
		if desc.ArtifactType != cosignArtifactType && desc.MediaType != cosignArtifactType {
			continue
		}
		if desc.Digest == "" {
			continue
		}
		_, rc, err := repo.FetchReference(ctx, desc.Digest.String())
		if err != nil {
			if errors.Is(err, errdef.ErrNotFound) {
				continue
			}
			transport = fmt.Errorf("fetch image signature for %s: %w", dgst, err)
			continue
		}
		raw, err := readLimited(rc, maxSigManifest)
		rc.Close()
		if err != nil {
			if errors.Is(err, errTooLarge) {
				return sigOutcome{invalid: imagepolicy.Invalid("signature manifest for %s is too large", dgst)}
			}
			transport = fmt.Errorf("fetch image signature for %s: %w", dgst, err)
			continue
		}
		got := m.verifySigManifest(ctx, repo, name, dgst.String(), raw, false, keys)
		if got.ok || got.invalid != nil {
			return got
		}
		if got.transport != nil {
			transport = got.transport
		}
	}
	if transport != nil {
		return sigOutcome{transport: transport}
	}
	return sigOutcome{}
}

func referrersURL(repo *remote.Repository, manifestDigest string) (string, error) {
	scheme := "https"
	if repo.PlainHTTP {
		scheme = "http"
	}
	q := url.Values{}
	q.Set("artifactType", cosignArtifactType)
	return fmt.Sprintf("%s://%s/v2/%s/referrers/%s?%s",
		scheme, repo.Reference.Host(), repo.Reference.Repository, manifestDigest, q.Encode()), nil
}

func doRegistry(repo *remote.Repository, req *http.Request) (*http.Response, error) {
	if repo.Client == nil {
		return http.DefaultClient.Do(req)
	}
	return repo.Client.Do(req)
}

type sigBlob struct {
	desc ocispec.Descriptor
	sig  []byte
}

// verifySigManifest checks one signature manifest. strict is the .sig tag:
// a manifest that is not a signature for this digest is invalid. Referrers
// that name a different subject are skipped.
func (m *Manager) verifySigManifest(ctx context.Context, repo *remote.Repository, name, want string, raw []byte, strict bool, keys []crypto.PublicKey) sigOutcome {
	blobs, skip, err := signatureBlobs(raw, want)
	if err != nil {
		return sigOutcome{invalid: imagepolicy.Invalid("cosign signature for %s: %s", want, err.Error())}
	}
	if skip {
		if strict {
			return sigOutcome{invalid: imagepolicy.Invalid("cosign signature for %s names a different manifest", want)}
		}
		return sigOutcome{}
	}
	if len(blobs) == 0 {
		if strict {
			return sigOutcome{invalid: imagepolicy.Invalid("cosign signature for %s has no simple-signing payload", want)}
		}
		return sigOutcome{}
	}
	var (
		transport error
		last      error
	)
	for _, blob := range blobs {
		if blob.desc.Size > maxSigPayload || blob.desc.Size < 0 {
			last = errors.New("signature payload is too large")
			continue
		}
		rc, err := repo.Fetch(ctx, blob.desc)
		if err != nil {
			transport = fmt.Errorf("fetch image signature for %s: %w", want, err)
			continue
		}
		payload, err := readLimited(rc, maxSigPayload)
		rc.Close()
		if err != nil {
			if errors.Is(err, errTooLarge) {
				last = errors.New("signature payload is too large")
				continue
			}
			transport = fmt.Errorf("fetch image signature for %s: %w", want, err)
			continue
		}
		if err := imagepolicy.VerifySimple(payload, blob.sig, keys, want, name); err != nil {
			last = err
			continue
		}
		return sigOutcome{ok: true}
	}
	if last != nil {
		return sigOutcome{invalid: imagepolicy.Invalid("cosign signature for %s: %s", want, last.Error())}
	}
	if transport != nil {
		return sigOutcome{transport: transport}
	}
	return sigOutcome{}
}

func signatureBlobs(raw []byte, want string) ([]sigBlob, bool, error) {
	var man ocispec.Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		return nil, false, errors.New("not a cosign signature manifest")
	}
	if man.Subject != nil && man.Subject.Digest != "" && man.Subject.Digest.String() != want {
		return nil, true, nil
	}
	var out []sigBlob
	for _, layer := range man.Layers {
		if layer.MediaType != cosignSimpleMediaType {
			continue
		}
		if layer.Annotations == nil || layer.Annotations[cosignSignatureAnnotation] == "" {
			continue
		}
		sig, err := imagepolicy.DecodeSignature(layer.Annotations[cosignSignatureAnnotation])
		if err != nil {
			return nil, false, err
		}
		out = append(out, sigBlob{desc: layer, sig: sig})
		if len(out) >= maxReferrers {
			break
		}
	}
	return out, false, nil
}

func readLimited(r io.Reader, n int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, n+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > n {
		return nil, errTooLarge
	}
	return body, nil
}
