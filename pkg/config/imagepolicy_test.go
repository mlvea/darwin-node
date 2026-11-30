package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateImagePolicy(t *testing.T) {
	ok := Default()
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}

	good := Default()
	good.ImagePolicyPath = writePolicyFile(t, "defaultAction: allow\nrules: []\n")
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}

	bad := Default()
	bad.ImagePolicyPath = writePolicyFile(t, "defaultAction: maybe\n")
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "image policy") {
		t.Fatalf("malformed policy: %v", err)
	}

	missing := Default()
	missing.ImagePolicyPath = filepath.Join(t.TempDir(), "missing.yaml")
	if err := missing.Validate(); err == nil || !strings.Contains(err.Error(), "image policy") {
		t.Fatalf("missing policy: %v", err)
	}

	unreadable := Default()
	dir := t.TempDir()
	key := filepath.Join(dir, "missing.pub")
	unreadable.ImagePolicyPath = writePolicyFile(t, "defaultAction: deny\nrules:\n  - prefix: ghcr.io/org\n    keys:\n      - path: "+key+"\n")
	if err := unreadable.Validate(); err == nil || !strings.Contains(err.Error(), "image policy") {
		t.Fatalf("unreadable key: %v", err)
	}
}

func TestImagePolicyEnv(t *testing.T) {
	path := writePolicyFile(t, "defaultAction: deny\nrules: []\n")
	t.Setenv("DARWIN_NODE_IMAGE_POLICY", path)
	c := Default()
	if err := c.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if c.ImagePolicyPath != path {
		t.Fatalf("path %q", c.ImagePolicyPath)
	}

	t.Setenv("DARWIN_NODE_IMAGE_POLICY", "")
	c = Default()
	c.ImagePolicyPath = path
	if err := c.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if c.ImagePolicyPath != path {
		t.Fatalf("empty env cleared the path: %q", c.ImagePolicyPath)
	}
}

func writePolicyFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
