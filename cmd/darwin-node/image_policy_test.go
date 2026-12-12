package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

func TestImagePolicyFlagBeatsEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := writeAllowPolicy(t, filepath.Join(dir, "env.yaml"))
	flagPath := writeAllowPolicy(t, filepath.Join(dir, "flag.yaml"))
	cfg, err := resolveForTest(t, map[string]string{"DARWIN_NODE_IMAGE_POLICY": envPath}, []string{"--image-policy", flagPath})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ImagePolicyPath != flagPath {
		t.Fatalf("path %q, want the flag", cfg.ImagePolicyPath)
	}
}

func TestImagePolicyEnvAppliesWhenFlagOmitted(t *testing.T) {
	path := writeAllowPolicy(t, filepath.Join(t.TempDir(), "policy.yaml"))
	cfg, err := resolveForTest(t, map[string]string{"DARWIN_NODE_IMAGE_POLICY": path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ImagePolicyPath != path {
		t.Fatalf("path %q, want the env value", cfg.ImagePolicyPath)
	}
}

func TestMalformedImagePolicyFailsStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("defaultAction: maybe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := resolveForTest(t, nil, []string{"--image-policy", path})
	if err == nil || !strings.Contains(err.Error(), "image policy") {
		t.Fatalf("startup: %v", err)
	}
}

func TestImagePolicyChartDefaultIsOff(t *testing.T) {
	vals := loadChartValues(t)
	policy, _ := vals["imagePolicy"].(map[string]any)
	if policy == nil || policy["enabled"] != false {
		t.Fatalf("imagePolicy = %v", policy)
	}
	if strings.TrimSpace(renderImagePolicy(t, vals)) != "" {
		t.Fatal("disabled image policy rendered a manifest")
	}
}

func TestImagePolicyChartRendersConfigMap(t *testing.T) {
	vals := loadChartValues(t)
	text := "defaultAction: deny\nrules: []\n"
	vals["imagePolicy"] = map[string]any{
		"enabled":   true,
		"name":      "darwin-node-image-policy",
		"mountPath": "/etc/darwin-node/image-policy.yaml",
		"policy":    text,
	}
	out := renderImagePolicy(t, vals)
	var obj struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name        string            `json:"name"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Data map[string]string `json:"data"`
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(out), 4096)
	if err := dec.Decode(&obj); err != nil {
		t.Fatal(err)
	}
	if obj.Kind != "ConfigMap" || obj.Metadata.Name != "darwin-node-image-policy" {
		t.Fatalf("object %+v", obj)
	}
	if obj.Data["policy.yaml"] != text {
		t.Fatalf("policy %q", obj.Data["policy.yaml"])
	}
	if obj.Metadata.Annotations["darwin.node/mount-path"] != "/etc/darwin-node/image-policy.yaml" {
		t.Fatalf("annotation %v", obj.Metadata.Annotations)
	}
	notes := renderChartFile(t, "templates/NOTES.txt", vals)
	if !strings.Contains(notes, "/etc/darwin-node/image-policy.yaml") || !strings.Contains(notes, "--image-policy") {
		t.Fatalf("notes:\n%s", notes)
	}
}

func writeAllowPolicy(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("defaultAction: allow\nrules: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func renderImagePolicy(t *testing.T, vals map[string]any) string {
	t.Helper()
	return renderChartFile(t, "templates/image-policy.yaml", vals)
}

func renderChartFile(t *testing.T, name string, vals map[string]any) string {
	t.Helper()
	b, err := os.ReadFile(chartPath(t, name))
	if err != nil {
		t.Fatal(err)
	}
	out, err := executeChartFile(name, b, vals)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func executeChartFile(name string, b []byte, vals map[string]any) (string, error) {
	tmpl, err := template.New(filepath.Base(name)).Funcs(chartTemplateFuncs()).Parse(string(b))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, chartCase{
		Values:  vals,
		Release: map[string]string{"Namespace": "darwin-system"},
	}); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func chartTemplateFuncs() template.FuncMap {
	return template.FuncMap{
		// NOTES.txt calls sprig join only for the serviceaccount identity,
		// and sprig fail for an unknown rollout ring. Go's parser still
		// requires the functions to exist.
		"join": func(sep string, v any) (string, error) {
			items, ok := v.([]any)
			if !ok {
				return "", fmt.Errorf("join: %T", v)
			}
			parts := make([]string, len(items))
			for i, item := range items {
				parts[i] = fmt.Sprint(item)
			}
			return strings.Join(parts, sep), nil
		},
		"fail": func(msg string) (string, error) {
			return "", errors.New(msg)
		},
	}
}
