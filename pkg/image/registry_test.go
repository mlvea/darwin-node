package image

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
)

// casRegistry is a minimal OCI distribution server: a content-addressable
// store with blob upload, manifest put/get, and tag resolution. Just enough
// for oras-go to push and pull against in tests.
type casRegistry struct {
	blobs     map[string][]byte // digest -> content
	manifests map[string][]byte // "<repo>@<digest>" -> bytes
	tags      map[string]string // "<repo>:<tag>" -> digest hex
	mtypes    map[string]string // "<repo>@<digest>" -> Content-Type
	referrers map[string][]referrerDesc
	srv       *httptest.Server
	// onBlob, if set, runs at the start of a blob GET or HEAD. Tests use
	// it to stall a pull. Set it only after pushes have finished.
	onBlob func(*http.Request)
	// manifestHook, if it returns true, handled a manifest GET or HEAD.
	manifestHook func(repo, reference string, w http.ResponseWriter, r *http.Request) bool
	// onReferrers runs when the OCI referrers API is called.
	onReferrers func()
}

type referrerDesc struct {
	MediaType    string `json:"mediaType"`
	Digest       string `json:"digest"`
	Size         int64  `json:"size"`
	ArtifactType string `json:"artifactType,omitempty"`
}

func newCASRegistry() *casRegistry {
	c := &casRegistry{
		blobs:     map[string][]byte{},
		manifests: map[string][]byte{},
		tags:      map[string]string{},
		mtypes:    map[string]string{},
		referrers: map[string][]referrerDesc{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", c.serve)
	c.srv = httptest.NewServer(mux)
	return c
}

func (c *casRegistry) close() { c.srv.Close() }

// refFor returns a pullable image reference for repo:tag on this server.
func (c *casRegistry) refFor(repo, tag string) string {
	host := strings.TrimPrefix(c.srv.URL, "http://")
	return host + "/" + repo + ":" + tag
}

var (
	blobUploadRe  = regexp.MustCompile(`^/v2/(.+)/blobs/uploads/$`)
	blobGetRe     = regexp.MustCompile(`^/v2/(.+)/blobs/(sha256:[0-9a-f]{64})$`)
	manifestPutRe = regexp.MustCompile(`^/v2/(.+)/manifests/([^/]+)$`)
	referrersRe   = regexp.MustCompile(`^/v2/(.+)/referrers/(sha256:[0-9a-f]{64})$`)
	uploadsDoneRe = regexp.MustCompile(`^/v2/.+/blobs/uploads/[a-z0-9-]+$`)
)

func (c *casRegistry) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/v2/":
		w.WriteHeader(http.StatusOK)
	case blobUploadRe.MatchString(path) && r.Method == http.MethodPost:
		w.Header().Set("Location", path+"test-upload-"+fmt.Sprint(len(c.blobs)))
		w.WriteHeader(http.StatusAccepted)
	case uploadsDoneRe.MatchString(path) && r.Method == http.MethodPut:
		digest := r.URL.Query().Get("digest")
		if digest == "" {
			http.Error(w, "missing digest", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		c.blobs[digest] = body
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.TrimPrefix(digest, "sha256:"))
		w.WriteHeader(http.StatusCreated)
	case blobGetRe.MatchString(path):
		if c.onBlob != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			c.onBlob(r)
		}
		parts := blobGetRe.FindStringSubmatch(path)
		if b, ok := c.blobs[parts[2]]; ok {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Docker-Content-Digest", parts[2])
			w.Write(b)
			return
		}
		http.Error(w, "blob not found", http.StatusNotFound)
	case manifestPutRe.MatchString(path) && (r.Method == http.MethodPut || r.Method == http.MethodPost):
		parts := manifestPutRe.FindStringSubmatch(path)
		body, _ := io.ReadAll(r.Body)
		sum := sha256Hex(body)
		c.manifests[parts[1]+"@sha256:"+sum] = body
		c.mtypes[parts[1]+"@sha256:"+sum] = r.Header.Get("Content-Type")
		if !strings.Contains(parts[2], ":") && !strings.HasPrefix(parts[2], "sha256:") {
			c.tags[parts[1]+":"+parts[2]] = sum
		}
		c.noteReferrer(parts[1], body)
		w.Header().Set("Docker-Content-Digest", "sha256:"+sum)
		w.WriteHeader(http.StatusCreated)
	case manifestPutRe.MatchString(path) && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		parts := manifestPutRe.FindStringSubmatch(path)
		ref := parts[2]
		if c.manifestHook != nil && c.manifestHook(parts[1], ref, w, r) {
			return
		}
		// A digest URL is sha256:<hex>. The store key is repo@sha256:<hex>,
		// so the algorithm prefix is not part of the hex that was stored.
		hexDigest := ""
		if strings.HasPrefix(ref, "sha256:") {
			hexDigest = strings.TrimPrefix(ref, "sha256:")
		} else {
			tagged := c.tags[parts[1]+":"+ref]
			if tagged == "" {
				http.Error(w, "manifest not found", http.StatusNotFound)
				return
			}
			hexDigest = tagged
		}
		key := parts[1] + "@sha256:" + hexDigest
		if m, ok := c.manifests[key]; ok {
			w.Header().Set("Content-Type", c.mtypes[key])
			w.Header().Set("Docker-Content-Digest", "sha256:"+sha256Hex(m))
			w.Write(m)
			return
		}
		http.Error(w, "manifest not found", http.StatusNotFound)
	case referrersRe.MatchString(path) && r.Method == http.MethodGet:
		if c.onReferrers != nil {
			c.onReferrers()
		}
		parts := referrersRe.FindStringSubmatch(path)
		want := r.URL.Query().Get("artifactType")
		var manifests []referrerDesc
		for _, item := range c.referrers[parts[1]+"@"+parts[2]] {
			if want == "" || item.ArtifactType == want {
				manifests = append(manifests, item)
			}
		}
		if manifests == nil {
			manifests = []referrerDesc{}
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schemaVersion": 2,
			"mediaType":     "application/vnd.oci.image.index.v1+json",
			"manifests":     manifests,
		})
	default:
		http.Error(w, "unsupported: "+path+" "+r.Method, http.StatusNotImplemented)
	}
}

func (c *casRegistry) noteReferrer(repo string, body []byte) {
	var man struct {
		ArtifactType string `json:"artifactType"`
		Subject      *struct {
			Digest string `json:"digest"`
		} `json:"subject"`
	}
	if json.Unmarshal(body, &man) != nil || man.Subject == nil || man.Subject.Digest == "" {
		return
	}
	c.referrers[repo+"@"+man.Subject.Digest] = append(c.referrers[repo+"@"+man.Subject.Digest], referrerDesc{
		MediaType:    "application/vnd.oci.image.manifest.v1+json",
		Digest:       "sha256:" + sha256Hex(body),
		Size:         int64(len(body)),
		ArtifactType: man.ArtifactType,
	})
}

// manifestOf returns the tag's digest and stored manifest bytes.
func (c *casRegistry) manifestOf(repo, tag string) (string, []byte) {
	hexSum := c.tags[repo+":"+tag]
	if hexSum == "" {
		return "", nil
	}
	return "sha256:" + hexSum, append([]byte(nil), c.manifests[repo+"@sha256:"+hexSum]...)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
