package provider

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"text/template"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

func TestHelmClusterRoleWatchesSnapshotInputs(t *testing.T) {
	objs := renderEgressRBAC(t, map[string]any{
		"identity":   "serviceaccount",
		"namespaces": []any{"build"},
	})
	var rules []egressPolicyRule
	for _, obj := range objs {
		if obj.Kind == "ClusterRole" {
			rules = append(rules, obj.Rules...)
		}
	}
	if !egressRuleHas(rules, "", "services", "list", "watch") {
		t.Fatal("ClusterRole missing services list/watch")
	}
	if !egressRuleHas(rules, "discovery.k8s.io", "endpointslices", "list", "watch") {
		t.Fatal("ClusterRole missing endpointslices list/watch")
	}
	if !egressRuleHas(rules, "networking.k8s.io", "networkpolicies", "list", "watch") {
		t.Fatal("ClusterRole missing networkpolicies list/watch")
	}
	if !egressRuleHas(rules, "", "namespaces", "list", "watch") {
		t.Fatal("ClusterRole missing namespaces list/watch")
	}
	if !egressRuleHas(rules, "", "nodes", "list", "watch") {
		t.Fatal("ClusterRole missing nodes list/watch")
	}
}

func TestHelmNodeIdentityStillRendersNoClusterRole(t *testing.T) {
	objs := renderEgressRBAC(t, map[string]any{
		"identity":   "node",
		"namespaces": []any{},
	})
	for _, obj := range objs {
		switch obj.Kind {
		case "ClusterRole", "Role", "ClusterRoleBinding", "RoleBinding":
			t.Fatalf("node identity rendered %s %s", obj.Kind, obj.Metadata.Name)
		}
	}
}

type egressPolicyRule struct {
	APIGroups []string `json:"apiGroups"`
	Resources []string `json:"resources"`
	Verbs     []string `json:"verbs"`
}

type egressRBACObject struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Rules []egressPolicyRule `json:"rules"`
}

func renderEgressRBAC(t *testing.T, rbac map[string]any) []egressRBACObject {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(chartRoot(t), "templates", "rbac.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := template.New("rbac.yaml").Funcs(template.FuncMap{
		"fail": func(msg string) (string, error) { return "", fmt.Errorf("%s", msg) },
	}).Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = tmpl.Execute(&buf, struct {
		Values  map[string]any
		Release map[string]string
	}{
		Values: map[string]any{
			"rbac":           rbac,
			"serviceAccount": map[string]any{"name": "darwin-node"},
			"clusterRole":    map[string]any{"name": "darwin-node"},
		},
		Release: map[string]string{"Namespace": "darwin-system"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(buf.String()), 4096)
	var objs []egressRBACObject
	for {
		var obj egressRBACObject
		err := dec.Decode(&obj)
		if err == io.EOF {
			return objs
		}
		if err != nil {
			t.Fatal(err)
		}
		if obj.Kind != "" {
			objs = append(objs, obj)
		}
	}
}

func egressRuleHas(rules []egressPolicyRule, group, resource string, verbs ...string) bool {
	for _, rule := range rules {
		foundRes := false
		for _, item := range rule.Resources {
			if item == resource {
				foundRes = true
			}
		}
		if !foundRes {
			continue
		}
		groupOK := group == "" && len(rule.APIGroups) == 0
		for _, item := range rule.APIGroups {
			if item == group {
				groupOK = true
			}
		}
		if !groupOK {
			continue
		}
		ok := true
		for _, verb := range verbs {
			has := false
			for _, got := range rule.Verbs {
				if got == verb {
					has = true
				}
			}
			if !has {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func chartRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "deploy", "helm", "darwin-node")
}
