package imagepolicy

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecideLongestPrefixWins(t *testing.T) {
	key := mustP256PEM(t)
	path := writePolicy(t, `
defaultAction: deny
requireDigest: true
rules:
  - prefix: ghcr.io/org
    action: deny
  - prefix: ghcr.io/org/macos
    action: verify
    requireDigest: false
    keys:
      - path: org.pub
  - registry: ghcr.io
    repository: org/other
    action: allow
`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "org.pub"), key, 0o600); err != nil {
		t.Fatal(err)
	}
	// Rewrite after the key exists. Load reads the key.
	p, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Decide("ghcr.io/org/macos:15")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionVerify || got.RequireDigest || got.Prefix != "ghcr.io/org/macos" || len(got.Keys) != 1 {
		t.Fatalf("longest rule: %+v", got)
	}
	denied, err := p.Decide("ghcr.io/org/linux:1")
	if err != nil {
		t.Fatal(err)
	}
	if denied.Action != ActionDeny || denied.Prefix != "ghcr.io/org" {
		t.Fatalf("shorter rule: %+v", denied)
	}
	allowed, err := p.Decide("ghcr.io/org/other/child:v1")
	if err != nil {
		t.Fatal(err)
	}
	if allowed.Action != ActionAllow || allowed.Prefix != "ghcr.io/org/other" {
		t.Fatalf("registry+repository: %+v", allowed)
	}
	def, err := p.Decide("example.com/team/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if def.Action != ActionDeny || def.Prefix != "" || def.RequireDigest {
		t.Fatalf("default: %+v", def)
	}
}

func TestPrefixDoesNotCrossPathBoundary(t *testing.T) {
	p := mustLoad(t, `
defaultAction: allow
rules:
  - prefix: ghcr.io/org
    action: deny
`)
	got, err := p.Decide("ghcr.io/org2/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionAllow || got.Prefix != "" {
		t.Fatalf("org2 matched org: %+v", got)
	}
	exact, err := p.Decide("ghcr.io/org:latest")
	if err != nil {
		t.Fatal(err)
	}
	if exact.Action != ActionDeny {
		t.Fatalf("exact repo: %+v", exact)
	}
}

func TestEqualPrefixKeepsEarlierRule(t *testing.T) {
	p := mustLoad(t, `
defaultAction: deny
rules:
  - prefix: ghcr.io/org/macos
    action: allow
  - prefix: ghcr.io/org/macos
    action: deny
`)
	got, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionAllow {
		t.Fatalf("later rule replaced the earlier one: %+v", got)
	}
}

func TestHostOnlyPrefixIsNotADockerHubName(t *testing.T) {
	p := mustLoad(t, `
defaultAction: deny
rules:
  - prefix: ghcr.io
    action: allow
`)
	got, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionAllow || got.Prefix != "ghcr.io" {
		t.Fatalf("host prefix: %+v", got)
	}
}

func TestDockerHubPrefixNormalizes(t *testing.T) {
	p := mustLoad(t, `
defaultAction: deny
rules:
  - prefix: docker.io/library/macos
    action: allow
`)
	got, err := p.Decide("macos:latest")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionAllow || got.Prefix != "docker.io/library/macos" {
		t.Fatalf("docker hub: %+v", got)
	}
}

func TestRequireDigestOverride(t *testing.T) {
	p := mustLoad(t, `
defaultAction: allow
requireDigest: true
rules:
  - prefix: ghcr.io/org/macos
    action: allow
    requireDigest: false
  - prefix: ghcr.io/org/strict
    action: allow
`)
	loose, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if loose.RequireDigest {
		t.Fatal("rule did not clear requireDigest")
	}
	strict, err := p.Decide("ghcr.io/org/strict:v1")
	if err != nil {
		t.Fatal(err)
	}
	if !strict.RequireDigest {
		t.Fatal("policy requireDigest did not apply")
	}
}

func TestNilPolicyAllows(t *testing.T) {
	var p *Policy
	got, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionAllow {
		t.Fatalf("%+v", got)
	}
}

func TestMalformedPolicy(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "missing default", body: "rules: []\n"},
		{name: "unknown default", body: "defaultAction: maybe\n"},
		{name: "unknown field", body: "defaultAction: allow\nextra: true\n"},
		{name: "glob", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org/*\n    action: allow\n"},
		{name: "tag in prefix", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org/macos:v1\n    action: allow\n"},
		{name: "both prefix and registry", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org\n    registry: ghcr.io\n    action: allow\n"},
		{name: "repository without registry", body: "defaultAction: allow\nrules:\n  - repository: org/macos\n    action: allow\n"},
		{name: "allow with keys", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org\n    action: allow\n    keys:\n      - |\n        -----BEGIN PUBLIC KEY-----\n        aaa\n        -----END PUBLIC KEY-----\n"},
		{name: "verify without keys", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org\n    action: verify\n"},
		{name: "empty action without keys", body: "defaultAction: allow\nrules:\n  - prefix: ghcr.io/org\n"},
		{name: "second document", body: "defaultAction: allow\n---\ndefaultAction: deny\n"},
		{name: "empty", body: "   \n"},
		{name: "private key", body: ""},
		{name: "p384", body: ""},
		{name: "missing key file", body: "defaultAction: deny\nrules:\n  - prefix: ghcr.io/org\n    keys:\n      - path: missing.pub\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body
			switch tc.name {
			case "private key":
				body = "defaultAction: deny\nrules:\n  - prefix: ghcr.io/org\n    keys:\n      - |\n        " + indentPEM(mustPrivatePEM(t))
			case "p384":
				body = "defaultAction: deny\nrules:\n  - prefix: ghcr.io/org\n    keys:\n      - |\n        " + indentPEM(mustP384PEM(t))
			}
			path := writePolicy(t, body)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), "image policy") {
				t.Fatalf("Load(%s) = %v", tc.name, err)
			}
		})
	}
}

func TestTooManyRules(t *testing.T) {
	var b strings.Builder
	b.WriteString("defaultAction: deny\nrules:\n")
	for i := 0; i < maxRules+1; i++ {
		b.WriteString("  - prefix: ghcr.io/r\n    action: allow\n")
	}
	_, err := Load(writePolicy(t, b.String()))
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatal(err)
	}
}

func TestPolicyFileTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, append([]byte("defaultAction: allow\n"), make([]byte, maxPolicyBytes)...), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatal(err)
	}
}

func TestJSONPolicyAndInlinePEM(t *testing.T) {
	pub := mustP256PEM(t)
	body := `{"defaultAction":"deny","rules":[{"prefix":"ghcr.io/org/macos","keys":[{"pem":` + jsonQuote(string(pub)) + `}]}]}`
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != ActionVerify || len(got.Keys) != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestTwoPEMBlocksAreBothTrusted(t *testing.T) {
	a := mustP256PEM(t)
	b := mustEd25519PEM(t)
	body := "defaultAction: deny\nrules:\n  - prefix: ghcr.io/org/macos\n    keys:\n      - |\n        " + indentPEM(append(append([]byte(nil), a...), b...))
	p, err := Load(writePolicy(t, body))
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Decide("ghcr.io/org/macos:v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Keys) != 2 {
		t.Fatalf("keys %d", len(got.Keys))
	}
}

func TestDenyAll(t *testing.T) {
	p := DenyAll(errors.New("image policy: missing"))
	_, err := p.Decide("ghcr.io/org/macos:v1")
	var pe *Error
	if !errors.As(err, &pe) || pe.PodReason() != ReasonDenied || !pe.Permanent() {
		t.Fatal(err)
	}
}

func TestRepositoryAndDigested(t *testing.T) {
	name, err := Repository("ghcr.io/org/macos:v1")
	if err != nil || name != "ghcr.io/org/macos" {
		t.Fatalf("%s %v", name, err)
	}
	name, err = Repository("macos:latest")
	if err != nil || name != "docker.io/library/macos" {
		t.Fatalf("hub %s %v", name, err)
	}
	if Digested("ghcr.io/org/macos:v1") {
		t.Fatal("tag looked digested")
	}
	if !Digested("ghcr.io/org/macos@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatal("digest ref was not digested")
	}
}

func mustLoad(t *testing.T, body string) *Policy {
	t.Helper()
	p, err := Load(writePolicy(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writePolicy(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func indentPEM(raw []byte) string {
	text := strings.TrimRight(string(raw), "\n")
	return strings.ReplaceAll(text, "\n", "\n        ") + "\n"
}

func jsonQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "\n", `\n`) + `"`
}

func mustP256PEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return marshalPub(t, &key.PublicKey)
}

func mustP384PEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return marshalPub(t, &key.PublicKey)
}

func mustEd25519PEM(t *testing.T) []byte {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return marshalPub(t, pub)
}

func mustPrivatePEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func marshalPub(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}
