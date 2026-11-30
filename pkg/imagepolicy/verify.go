package imagepolicy

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/opencontainers/go-digest"
)

// Cosign simple-signing payload type. The signature covers the payload
// bytes exactly as they are stored in the registry, not a re-encoding.
const SimpleSigningType = "cosign container image signature"

type simplePayload struct {
	Critical struct {
		Identity struct {
			DockerReference string `json:"docker-reference"`
		} `json:"identity"`
		Image struct {
			DockerManifestDigest string `json:"docker-manifest-digest"`
		} `json:"image"`
		Type string `json:"type"`
	} `json:"critical"`
}

// VerifySimple checks one keyed cosign simple-signing signature.
// manifestDigest is the resolved image manifest. repository is the
// normalized repository name (no tag, no digest). keys are trusted
// public keys; any one match is enough. ECDSA signatures are ASN.1
// over SHA-256. Ed25519 signatures are raw.
func VerifySimple(payload, sig []byte, keys []crypto.PublicKey, manifestDigest, repository string) error {
	if len(keys) == 0 {
		return errors.New("no trusted key")
	}
	if len(payload) == 0 || len(sig) == 0 {
		return errors.New("signature does not match a trusted key")
	}
	if !anyKey(keys, payload, sig) {
		return errors.New("signature does not match a trusted key")
	}
	return checkSimplePayload(payload, manifestDigest, repository)
}

func anyKey(keys []crypto.PublicKey, payload, sig []byte) bool {
	for _, key := range keys {
		if verifyKey(key, payload, sig) {
			return true
		}
	}
	return false
}

func verifyKey(key crypto.PublicKey, payload, sig []byte) bool {
	switch pub := key.(type) {
	case *ecdsa.PublicKey:
		sum := sha256.Sum256(payload)
		return ecdsa.VerifyASN1(pub, sum[:], sig)
	case ed25519.PublicKey:
		return ed25519.Verify(pub, payload, sig)
	default:
		return false
	}
}

func checkSimplePayload(payload []byte, manifestDigest, repository string) error {
	var body simplePayload
	if err := json.Unmarshal(payload, &body); err != nil {
		return fmt.Errorf("signature payload is not cosign simple signing: %w", err)
	}
	if body.Critical.Type != SimpleSigningType {
		return fmt.Errorf("signature type %q is not a cosign image signature", body.Critical.Type)
	}
	got, err := digest.Parse(body.Critical.Image.DockerManifestDigest)
	if err != nil {
		return fmt.Errorf("signature digest: %w", err)
	}
	want, err := digest.Parse(manifestDigest)
	if err != nil {
		return fmt.Errorf("manifest digest: %w", err)
	}
	if got != want {
		return fmt.Errorf("signature is for manifest %s, not %s", got, want)
	}
	claimed, err := Repository(body.Critical.Identity.DockerReference)
	if err != nil || claimed != repository {
		return fmt.Errorf("signature is for repository %q, not %s", body.Critical.Identity.DockerReference, repository)
	}
	return nil
}

// DecodeSignature accepts standard or raw base64, which is how cosign
// stores dev.cosignproject.cosign/signature.
func DecodeSignature(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("signature encoding is not base64")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return checkSigLen(b)
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return checkSigLen(b)
	}
	return nil, errors.New("signature encoding is not base64")
}

func checkSigLen(b []byte) ([]byte, error) {
	// P-256 ASN.1 is about 70 bytes. Ed25519 is 64. A larger blob is not
	// a signature this verifier accepts, and must not be treated as one.
	if len(b) == 0 || len(b) > 256 {
		return nil, errors.New("signature length is not a P-256 or Ed25519 signature")
	}
	return b, nil
}
