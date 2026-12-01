package kueue

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
)

func TestPriorityClassesDoNotPreempt(t *testing.T) {
	objs := loadExample(t)
	want := map[string]float64{
		"darwin-ci-critical":   100000,
		"darwin-ci-default":    10000,
		"darwin-ci-background": 1000,
	}
	got := map[string]float64{}
	for _, obj := range objs {
		if kindOf(obj) != "PriorityClass" {
			continue
		}
		name := metaName(obj)
		got[name] = numberAt(t, obj, "value")
		if apiVersionOf(obj) != "scheduling.k8s.io/v1" {
			t.Fatalf("%s apiVersion %q", name, apiVersionOf(obj))
		}
		if strAt(t, obj, "preemptionPolicy") != "Never" {
			t.Fatalf("%s preemptionPolicy %q, want Never", name, strAt(t, obj, "preemptionPolicy"))
		}
		if global, ok := dig(obj, "globalDefault"); ok && global != false {
			t.Fatalf("%s globalDefault %v, want false", name, global)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("priority classes %#v, want %#v", got, want)
	}
	for name, value := range want {
		if got[name] != value {
			t.Fatalf("%s value %v, want %v", name, got[name], value)
		}
	}
}

func TestResourceFlavorMatchesMacOSNode(t *testing.T) {
	flavor := findNamed(t, loadExample(t), "ResourceFlavor", "darwin-macos-slot")
	if apiVersionOf(flavor) != "kueue.x-k8s.io/v1beta2" {
		t.Fatalf("apiVersion %q", apiVersionOf(flavor))
	}
	labels, ok := dig(flavor, "spec", "nodeLabels")
	if !ok {
		t.Fatal("spec.nodeLabels missing")
	}
	gotLabels, ok := labels.(map[string]any)
	if !ok || len(gotLabels) != 1 || gotLabels["darwin.node/os"] != "macos" {
		t.Fatalf("nodeLabels %#v, want darwin.node/os=macos only", labels)
	}
	got := tolerationSet(t, flavor)
	want := []tol{
		{key: "darwin.node/os", op: "Equal", value: "macos", effect: "NoSchedule"},
		{key: "darwin.node/macos", op: "Equal", value: "true", effect: "NoSchedule"},
		{key: "virtual-kubelet.io/provider", op: "Equal", value: "darwin-node", effect: "NoSchedule"},
		{key: "darwin.node/nat-only", op: "Equal", value: "true", effect: "NoSchedule"},
	}
	if len(got) != len(want) {
		t.Fatalf("tolerations %#v, want the four default node taints", got)
	}
	for _, item := range want {
		if !got[item] {
			t.Fatalf("missing toleration %+v", item)
		}
	}
}

func TestTeamClusterQueuesBorrowWithoutPreemption(t *testing.T) {
	objs := loadExample(t)
	for _, team := range []string{"team-a", "team-b"} {
		cq := findNamed(t, objs, "ClusterQueue", team)
		if apiVersionOf(cq) != "kueue.x-k8s.io/v1beta2" {
			t.Fatalf("%s apiVersion %q", team, apiVersionOf(cq))
		}
		if strAt(t, cq, "spec", "cohortName") != "darwin-fleet" {
			t.Fatalf("%s cohortName %q", team, strAt(t, cq, "spec", "cohortName"))
		}
		if strAt(t, cq, "spec", "queueingStrategy") != "BestEffortFIFO" {
			t.Fatalf("%s queueingStrategy %q", team, strAt(t, cq, "spec", "queueingStrategy"))
		}
		if strAt(t, cq, "spec", "admissionScope", "admissionMode") != "UsageBasedAdmissionFairSharing" {
			t.Fatalf("%s admissionMode %q", team, strAt(t, cq, "spec", "admissionScope", "admissionMode"))
		}
		if strAt(t, cq, "spec", "preemption", "reclaimWithinCohort") != "Never" {
			t.Fatal(team + " reclaimWithinCohort")
		}
		if strAt(t, cq, "spec", "preemption", "borrowWithinCohort", "policy") != "Never" {
			t.Fatal(team + " borrowWithinCohort.policy")
		}
		if strAt(t, cq, "spec", "preemption", "withinClusterQueue") != "Never" {
			t.Fatal(team + " withinClusterQueue")
		}
		if policy, ok := dig(cq, "spec", "stopPolicy"); ok && policy != "None" {
			t.Fatalf("%s stopPolicy %v evicts admitted work", team, policy)
		}
		if _, ok := dig(cq, "spec", "fairSharing"); ok {
			t.Fatalf("%s spec.fairSharing enables cohort preemption sharing", team)
		}
		selector, ok := dig(cq, "spec", "namespaceSelector", "matchLabels")
		if !ok {
			t.Fatalf("%s namespaceSelector", team)
		}
		labels, ok := selector.(map[string]any)
		if !ok || labels["kubernetes.io/metadata.name"] != team {
			t.Fatalf("%s namespaceSelector %#v", team, selector)
		}
		groups, ok := dig(cq, "spec", "resourceGroups")
		if !ok {
			t.Fatalf("%s resourceGroups", team)
		}
		list, ok := groups.([]any)
		if !ok || len(list) != 1 {
			t.Fatalf("%s resourceGroups %#v", team, groups)
		}
		group, ok := list[0].(map[string]any)
		if !ok {
			t.Fatalf("%s resource group %#v", team, list[0])
		}
		covered, ok := group["coveredResources"].([]any)
		if !ok || len(covered) != 1 || covered[0] != "darwin.node/vm-slot" {
			t.Fatalf("%s coveredResources %#v", team, group["coveredResources"])
		}
		flavors, ok := group["flavors"].([]any)
		if !ok || len(flavors) != 1 {
			t.Fatalf("%s flavors %#v", team, group["flavors"])
		}
		flavor, ok := flavors[0].(map[string]any)
		if !ok || flavor["name"] != "darwin-macos-slot" {
			t.Fatalf("%s flavor %#v", team, flavors[0])
		}
		resources, ok := flavor["resources"].([]any)
		if !ok || len(resources) != 1 {
			t.Fatalf("%s flavor resources %#v", team, flavor["resources"])
		}
		quota, ok := resources[0].(map[string]any)
		if !ok || quota["name"] != "darwin.node/vm-slot" {
			t.Fatalf("%s quota %#v", team, resources[0])
		}
		if !quantityIs(quota["nominalQuota"], "1") || !quantityIs(quota["borrowingLimit"], "1") {
			t.Fatalf("%s quota nominal=%v borrowing=%v, want 1 and 1", team, quota["nominalQuota"], quota["borrowingLimit"])
		}
		if _, ok := quota["lendingLimit"]; ok {
			t.Fatalf("%s lendingLimit would hold nominal quota back from the cohort", team)
		}
	}
}

func TestLocalQueuePerTeamNamespace(t *testing.T) {
	objs := loadExample(t)
	for _, team := range []string{"team-a", "team-b"} {
		ns := findNamed(t, objs, "Namespace", team)
		if apiVersionOf(ns) != "v1" {
			t.Fatalf("%s namespace apiVersion %q", team, apiVersionOf(ns))
		}
		lq := findNamespaced(t, objs, "LocalQueue", team, "darwin-ci")
		if apiVersionOf(lq) != "kueue.x-k8s.io/v1beta2" {
			t.Fatalf("%s LocalQueue apiVersion %q", team, apiVersionOf(lq))
		}
		if strAt(t, lq, "spec", "clusterQueue") != team {
			t.Fatalf("%s clusterQueue %q", team, strAt(t, lq, "spec", "clusterQueue"))
		}
		if !quantityIs(mustDig(t, lq, "spec", "fairSharing", "weight"), "1") {
			t.Fatalf("%s fairSharing.weight %v", team, mustDig(t, lq, "spec", "fairSharing", "weight"))
		}
	}
}

func TestAdmissionFairSharingHalfLifeIsExplicit(t *testing.T) {
	path := filepath.Join(kueueDir(t), "base", "admission-fair-sharing-config.yaml")
	docs := decodeYAML(t, path)
	if len(docs) != 1 {
		t.Fatalf("%s: %d documents, want the controller config only", path, len(docs))
	}
	cfg := docs[0]
	if kindOf(cfg) != "Configuration" || apiVersionOf(cfg) != "config.kueue.x-k8s.io/v1beta2" {
		t.Fatalf("config %s %s", apiVersionOf(cfg), kindOf(cfg))
	}
	if _, ok := dig(cfg, "fairSharing"); ok {
		t.Fatal("fairSharing is the preemptive cohort mode; this fleet sets admissionFairSharing only")
	}
	// Kueue leaves usageHalfLifeTime at 0s when the field is omitted, which
	// resets usage immediately and disables ordering (kubernetes-sigs/kueue#11134).
	if strAt(t, cfg, "admissionFairSharing", "usageHalfLifeTime") != "2h" {
		t.Fatalf("usageHalfLifeTime %q, want 2h", strAt(t, cfg, "admissionFairSharing", "usageHalfLifeTime"))
	}
	if strAt(t, cfg, "admissionFairSharing", "usageSamplingInterval") != "1m" {
		t.Fatalf("usageSamplingInterval %q, want 1m", strAt(t, cfg, "admissionFairSharing", "usageSamplingInterval"))
	}
	weights, ok := dig(cfg, "admissionFairSharing", "resourceWeights")
	if !ok {
		t.Fatal("resourceWeights missing")
	}
	got, ok := weights.(map[string]any)
	if !ok {
		t.Fatalf("resourceWeights %#v", weights)
	}
	if !quantityIs(got["darwin.node/vm-slot"], "1") || !quantityIs(got["cpu"], "0") || !quantityIs(got["memory"], "0") {
		t.Fatalf("resourceWeights %#v, want slot weight 1 and cpu/memory ignored", got)
	}
	for _, obj := range loadExample(t) {
		if kindOf(obj) == "Configuration" || kindOf(obj) == "ConfigMap" {
			t.Fatalf("example kustomize includes %s; applying it would replace the Kueue controller config", kindOf(obj))
		}
	}
}

func TestExampleCIPodIsNotApplied(t *testing.T) {
	for _, obj := range loadExample(t) {
		if kindOf(obj) == "Pod" {
			t.Fatal("kubectl apply -k deploy/kueue would create a pod")
		}
	}
	pod := decodeYAML(t, filepath.Join(kueueDir(t), "examples", "ci-pod.yaml"))
	if len(pod) != 1 || kindOf(pod[0]) != "Pod" {
		t.Fatal("examples/ci-pod.yaml")
	}
	obj := pod[0]
	labels, ok := dig(obj, "metadata", "labels")
	if !ok {
		t.Fatal("pod labels")
	}
	gotLabels, ok := labels.(map[string]any)
	if !ok || gotLabels["kueue.x-k8s.io/queue-name"] != "darwin-ci" {
		t.Fatalf("queue label %#v", labels)
	}
	if strAt(t, obj, "spec", "priorityClassName") != "darwin-ci-default" {
		t.Fatal("priorityClassName")
	}
	if strAt(t, obj, "spec", "restartPolicy") != "Never" {
		t.Fatal("restartPolicy")
	}
	if numberAt(t, obj, "spec", "activeDeadlineSeconds") != 5400 {
		t.Fatal("activeDeadlineSeconds")
	}
	containers, ok := dig(obj, "spec", "containers")
	if !ok {
		t.Fatal("containers")
	}
	list, ok := containers.([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("containers %#v", containers)
	}
	container, ok := list[0].(map[string]any)
	if !ok {
		t.Fatal("container")
	}
	requests, ok := container["resources"].(map[string]any)["requests"].(map[string]any)
	if !ok || !quantityIs(requests["darwin.node/vm-slot"], "1") {
		t.Fatalf("requests %#v", container["resources"])
	}
	prefs, ok := dig(obj, "spec", "affinity", "nodeAffinity", "preferredDuringSchedulingIgnoredDuringExecution")
	if !ok {
		t.Fatal("preferred nodeAffinity")
	}
	prefList, ok := prefs.([]any)
	if !ok || len(prefList) != 1 {
		t.Fatalf("preferences %#v", prefs)
	}
	pref, ok := prefList[0].(map[string]any)
	if !ok || numberAt(t, pref, "weight") != 100 {
		t.Fatalf("preference %#v", prefList[0])
	}
	exprs, ok := dig(pref, "preference", "matchExpressions")
	if !ok {
		t.Fatal("matchExpressions")
	}
	exprList, ok := exprs.([]any)
	if !ok || len(exprList) != 1 {
		t.Fatalf("matchExpressions %#v", exprs)
	}
	expr, ok := exprList[0].(map[string]any)
	if !ok {
		t.Fatal("matchExpression")
	}
	key, _ := expr["key"].(string)
	if !imageLabelKey.MatchString(key) {
		t.Fatalf("affinity key %q, want cache.darwin.node/img- plus 12 hex digits", key)
	}
	if expr["operator"] != "Exists" {
		t.Fatalf("operator %v", expr["operator"])
	}
	if _, ok := dig(obj, "spec", "affinity", "nodeAffinity", "requiredDuringSchedulingIgnoredDuringExecution"); ok {
		t.Fatal("image affinity is preferred so a node without the digest label can still take a free slot")
	}
}

func TestMultiTeamDocStatesOperatorContract(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "multi-team-queueing.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, phrase := range []string{
		"v0.21.0",
		"kueue.x-k8s.io/v1beta2",
		"config.kueue.x-k8s.io/v1beta2",
		"UsageBasedAdmissionFairSharing",
		"usageHalfLifeTime",
		"usageSamplingInterval",
		"11134",
		"static CI concurrency caps",
		"custom scheduler",
		"darwin-fleet",
		"cohortName",
		"Jain",
		"0.90",
		"darwin_node_slot_occupied_seconds_total",
		"kueue.x-k8s.io/queue-name",
		"cancel-in-progress",
		"cancel_intermediate_builds",
		"interruptible",
		"activeDeadlineSeconds",
		"5400",
		"ImageLocality",
		"Node.Status.Images",
		"cache.darwin.node/img-",
		"not yet implemented",
		"AutoscalingRunnerSet",
		"maxRunners",
		"nominalQuota",
		"borrowingLimit",
		"darwin.node/os",
		"BestEffortFIFO",
		"kueue-manager-config",
		"controller_manager_config.yaml",
	} {
		if !strings.Contains(text, phrase) {
			t.Errorf("docs/multi-team-queueing.md missing %q", phrase)
		}
	}
}

func TestKustomizeTreeHasNoOrphanManifests(t *testing.T) {
	root := kueueDir(t)
	referenced := map[string]bool{}
	collectKustomizeFiles(t, root, referenced)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		switch rel {
		case filepath.Join("base", "admission-fair-sharing-config.yaml"), filepath.Join("examples", "ci-pod.yaml"):
			return nil
		}
		if !referenced[path] {
			t.Errorf("unreferenced manifest %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var imageLabelKey = regexp.MustCompile(`^cache\.darwin\.node/img-[0-9a-f]{12}$`)

func loadExample(t *testing.T) []map[string]any {
	t.Helper()
	return loadKustomize(t, kueueDir(t))
}

func loadKustomize(t *testing.T, dir string) []map[string]any {
	t.Helper()
	kustPath := filepath.Join(dir, "kustomization.yaml")
	docs := decodeYAML(t, kustPath)
	if len(docs) != 1 || kindOf(docs[0]) != "Kustomization" {
		t.Fatalf("%s: want one Kustomization", kustPath)
	}
	raw, ok := docs[0]["resources"].([]any)
	if !ok || len(raw) == 0 {
		t.Fatalf("%s: resources missing", kustPath)
	}
	var out []map[string]any
	for _, item := range raw {
		rel, ok := item.(string)
		if !ok {
			t.Fatalf("%s: resource %#v", kustPath, item)
		}
		target := filepath.Clean(filepath.Join(dir, rel))
		if !strings.HasPrefix(target, filepath.Clean(kueueDir(t))+string(os.PathSeparator)) && target != filepath.Clean(kueueDir(t)) {
			t.Fatalf("%s points outside deploy/kueue: %s", kustPath, rel)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("resource %s: %v", target, err)
		}
		if info.IsDir() {
			out = append(out, loadKustomize(t, target)...)
			continue
		}
		out = append(out, decodeYAML(t, target)...)
	}
	return out
}

func collectKustomizeFiles(t *testing.T, dir string, referenced map[string]bool) {
	t.Helper()
	kustPath := filepath.Join(dir, "kustomization.yaml")
	referenced[kustPath] = true
	docs := decodeYAML(t, kustPath)
	raw, ok := docs[0]["resources"].([]any)
	if !ok {
		t.Fatalf("%s: resources missing", kustPath)
	}
	for _, item := range raw {
		rel := item.(string)
		target := filepath.Clean(filepath.Join(dir, rel))
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("resource %s: %v", target, err)
		}
		if info.IsDir() {
			collectKustomizeFiles(t, target, referenced)
			continue
		}
		referenced[target] = true
	}
}

func decodeYAML(t *testing.T, path string) []map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	dec := k8syaml.NewYAMLToJSONDecoder(bytes.NewReader(body))
	var docs []map[string]any
	for {
		var obj map[string]any
		err := dec.Decode(&obj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if len(obj) == 0 {
			continue
		}
		docs = append(docs, obj)
	}
	if len(docs) == 0 {
		t.Fatalf("%s: no documents", path)
	}
	return docs
}

func kueueDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Dir(file)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	return filepath.Clean(filepath.Join(kueueDir(t), "..", ".."))
}

func findNamed(t *testing.T, objs []map[string]any, kind, name string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, obj := range objs {
		if kindOf(obj) == kind && metaName(obj) == name {
			if found != nil {
				t.Fatalf("duplicate %s %s", kind, name)
			}
			found = obj
		}
	}
	if found == nil {
		t.Fatalf("no %s %s", kind, name)
	}
	return found
}

func findNamespaced(t *testing.T, objs []map[string]any, kind, namespace, name string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, obj := range objs {
		if kindOf(obj) != kind || metaName(obj) != name {
			continue
		}
		meta, _ := obj["metadata"].(map[string]any)
		ns, _ := meta["namespace"].(string)
		if ns != namespace {
			continue
		}
		if found != nil {
			t.Fatalf("duplicate %s %s/%s", kind, namespace, name)
		}
		found = obj
	}
	if found == nil {
		t.Fatalf("no %s %s/%s", kind, namespace, name)
	}
	return found
}

type tol struct {
	key, op, value, effect string
}

func tolerationSet(t *testing.T, obj map[string]any) map[tol]bool {
	t.Helper()
	raw, ok := dig(obj, "spec", "tolerations")
	if !ok {
		t.Fatal("spec.tolerations missing")
	}
	list, ok := raw.([]any)
	if !ok {
		t.Fatalf("tolerations %#v", raw)
	}
	got := map[tol]bool{}
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("toleration %#v", item)
		}
		got[tol{
			key:    fmtString(entry["key"]),
			op:     fmtString(entry["operator"]),
			value:  fmtString(entry["value"]),
			effect: fmtString(entry["effect"]),
		}] = true
	}
	return got
}

func fmtString(v any) string {
	s, _ := v.(string)
	return s
}

func kindOf(obj map[string]any) string {
	s, _ := obj["kind"].(string)
	return s
}

func apiVersionOf(obj map[string]any) string {
	s, _ := obj["apiVersion"].(string)
	return s
}

func metaName(obj map[string]any) string {
	meta, _ := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	return name
}

func dig(obj map[string]any, path ...string) (any, bool) {
	var cur any = obj
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func mustDig(t *testing.T, obj map[string]any, path ...string) any {
	t.Helper()
	v, ok := dig(obj, path...)
	if !ok {
		t.Fatalf("%s %s missing %s", kindOf(obj), metaName(obj), strings.Join(path, "."))
	}
	return v
}

func strAt(t *testing.T, obj map[string]any, path ...string) string {
	t.Helper()
	v := mustDig(t, obj, path...)
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: %s = %#v, want string", metaName(obj), strings.Join(path, "."), v)
	}
	return s
}

func numberAt(t *testing.T, obj map[string]any, path ...string) float64 {
	t.Helper()
	v := mustDig(t, obj, path...)
	n, ok := v.(float64)
	if !ok {
		t.Fatalf("%s: %s = %#v, want number", metaName(obj), strings.Join(path, "."), v)
	}
	return n
}

func quantityIs(v any, want string) bool {
	switch n := v.(type) {
	case string:
		return n == want
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64) == want
	default:
		return false
	}
}
