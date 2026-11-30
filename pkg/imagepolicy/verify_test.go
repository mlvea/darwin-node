package imagepolicy

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
)

func TestVerifySimpleECDSAAndEd25519(t *testing.T) {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	repo := "ghcr.io/org/macos"
	payload := payloadFor(t, repo, digest)

	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	ecSig, err := ecdsa.SignASN1(rand.Reader, ec, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySimple(payload, ecSig, []crypto.PublicKey{&ec.PublicKey}, digest, repo); err != nil {
		t.Fatal(err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edSig := ed25519.Sign(edPriv, payload)
	if err := VerifySimple(payload, edSig, []crypto.PublicKey{edPub}, digest, repo); err != nil {
		t.Fatal(err)
	}

	// Either key in the set is enough. The unused key is a different P-256.
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySimple(payload, edSig, []crypto.PublicKey{&other.PublicKey, edPub}, digest, repo); err != nil {
		t.Fatal(err)
	}
}

func TestVerifySimpleRejectsWrongKeyDigestAndRepo(t *testing.T) {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherDigest := "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	repo := "ghcr.io/org/macos"
	payload := payloadFor(t, repo, digest)
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	sig, err := ecdsa.SignASN1(rand.Reader, ec, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySimple(payload, sig, []crypto.PublicKey{&wrong.PublicKey}, digest, repo); err == nil || !strings.Contains(err.Error(), "trusted key") {
		t.Fatalf("wrong key: %v", err)
	}
	if err := VerifySimple(payload, sig, []crypto.PublicKey{&ec.PublicKey}, otherDigest, repo); err == nil || !strings.Contains(err.Error(), otherDigest) {
		t.Fatalf("wrong digest: %v", err)
	}
	if err := VerifySimple(payload, sig, []crypto.PublicKey{&ec.PublicKey}, digest, "ghcr.io/org/other"); err == nil || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("wrong repo: %v", err)
	}
	tagged := payloadFor(t, repo+":moved", digest)
	sum = sha256.Sum256(tagged)
	taggedSig, err := ecdsa.SignASN1(rand.Reader, ec, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySimple(tagged, taggedSig, []crypto.PublicKey{&ec.PublicKey}, digest, repo); err != nil {
		t.Fatalf("tag in docker-reference should be stripped: %v", err)
	}
}

func payloadFor(t *testing.T, repo, digest string) []byte {
	t.Helper()
	body := simplePayload{}
	body.Critical.Identity.DockerReference = repo
	body.Critical.Image.DockerManifestDigest = digest
	body.Critical.Type = SimpleSigningType
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
