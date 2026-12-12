package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/hostconfig"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHostConfigConditionTransitions(t *testing.T) {
	rep := sampleHostReport(t)
	p := NewStatusProvider(healthyInv())
	st := &hostConfigState{version: "dev", ring: "canary", proto: "1..1"}
	bindHostConfig(p, st)

	n := p.nodeSnapshot()
	c := mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionUnknown || c.Reason != "HostConfigPending" {
		t.Fatalf("before probe: %+v", c)
	}
	if n.Labels[hostconfig.LabelConfigHash] != "" {
		t.Fatal("config hash published before a probe")
	}
	if n.Labels[hostconfig.LabelRolloutRing] != "canary" || n.Labels[hostconfig.LabelAgentVersion] != "dev" {
		t.Fatalf("labels %v", n.Labels)
	}

	st.mu.Lock()
	st.report = rep
	st.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionUnknown || c.Reason != "NoDesiredHash" {
		t.Fatalf("no desired: %+v", c)
	}
	unknownAt := c.LastTransitionTime
	if n.Labels[hostconfig.LabelConfigHash] != rep.Prefix {
		t.Fatalf("prefix label %q", n.Labels[hostconfig.LabelConfigHash])
	}
	if n.Annotations[hostconfig.AnnAppliedConfigHash] != rep.Hash {
		t.Fatalf("applied %q", n.Annotations[hostconfig.AnnAppliedConfigHash])
	}
	if n.Labels[hostconfig.LabelHostOSBuild] != "24E263" || n.Labels[hostconfig.LabelHostOSVersion] != "15.4.1" {
		t.Fatalf("os labels %v", n.Labels)
	}
	if n.Labels[hostconfig.LabelSupervisorWire] != "1" || n.Annotations[hostconfig.AnnGuestProtoRange] != "1..1" {
		t.Fatalf("wire/proto labels %v ann %v", n.Labels, n.Annotations)
	}

	time.Sleep(20 * time.Millisecond)
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if !c.LastTransitionTime.Equal(&unknownAt) {
		t.Fatalf("unknown transition moved %s -> %s", unknownAt.Format(time.RFC3339Nano), c.LastTransitionTime.Format(time.RFC3339Nano))
	}
	if !c.LastHeartbeatTime.After(unknownAt.Time) {
		t.Fatal("heartbeat did not move while the status stayed Unknown")
	}
	prevBeat := c.LastHeartbeatTime

	st.noteAnnotations(map[string]string{hostconfig.AnnDesiredConfigHash: rep.Hash})
	time.Sleep(20 * time.Millisecond)
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionTrue || c.Reason != "ConfigMatch" {
		t.Fatalf("match: %+v", c)
	}
	if !c.LastTransitionTime.After(unknownAt.Time) {
		t.Fatalf("match transition %s did not move past %s", c.LastTransitionTime.Format(time.RFC3339Nano), unknownAt.Format(time.RFC3339Nano))
	}
	matchAt := c.LastTransitionTime

	time.Sleep(20 * time.Millisecond)
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if !c.LastTransitionTime.Equal(&matchAt) {
		t.Fatal("ConfigMatch transition moved while status stayed True")
	}
	if !c.LastHeartbeatTime.After(prevBeat.Time) {
		t.Fatal("heartbeat did not move across publishes")
	}

	st.noteAnnotations(map[string]string{
		hostconfig.AnnDesiredConfigHash: strings.Repeat("c", 64),
		hostconfig.AnnDesiredComponents: `{"pf_anchor_sha256":"other","launchd_plists_sha256":"other"}`,
	})
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionFalse || c.Reason != "PfDrift" {
		t.Fatalf("pf: %+v", c)
	}
	if !c.LastTransitionTime.After(matchAt.Time) {
		t.Fatal("drift transition did not move")
	}
	driftAt := c.LastTransitionTime

	st.noteAnnotations(map[string]string{
		hostconfig.AnnDesiredConfigHash: strings.Repeat("c", 64),
		hostconfig.AnnDesiredComponents: `{"launchd_plists_sha256":"other","host_invariants":"other"}`,
	})
	time.Sleep(20 * time.Millisecond)
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionFalse || c.Reason != "PlistDrift" {
		t.Fatalf("plist: %+v", c)
	}
	if !c.LastTransitionTime.Equal(&driftAt) {
		t.Fatal("reason change moved LastTransitionTime")
	}

	rep.AutoUpdate = true
	st.mu.Lock()
	st.report = rep
	st.mu.Unlock()
	st.noteAnnotations(map[string]string{hostconfig.AnnDesiredConfigHash: rep.Hash})
	n = p.nodeSnapshot()
	c = mustHostConfigCond(t, n, hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionFalse || c.Reason != "AutoUpdateEnabled" {
		t.Fatalf("auto: %+v", c)
	}

	assertLabelValues(t, n)
}

func TestHostConfigLabelValueBounds(t *testing.T) {
	rep := sampleHostReport(t)
	rep.OSBuild = "24E263 (beta)/arm64+" + strings.Repeat("Z", 80)
	rep.OSVersion = "15.4.1"
	p := NewStatusProvider(healthyInv())
	st := &hostConfigState{
		version: "v1.2.3+sha/" + strings.Repeat("abcdef", 20),
		ring:    "early",
		proto:   "1..1",
		report:  rep,
	}
	bindHostConfig(p, st)
	n := p.nodeSnapshot()
	assertLabelValues(t, n)
	if strings.Contains(n.Labels[hostconfig.LabelAgentVersion], "+") || strings.Contains(n.Labels[hostconfig.LabelAgentVersion], "/") {
		t.Fatalf("version %q", n.Labels[hostconfig.LabelAgentVersion])
	}
	if len(n.Labels[hostconfig.LabelHostOSBuild]) > 63 || strings.Contains(n.Labels[hostconfig.LabelHostOSBuild], " ") {
		t.Fatalf("build %q", n.Labels[hostconfig.LabelHostOSBuild])
	}
	if n.Labels[hostconfig.LabelRolloutRing] != "early" {
		t.Fatal(n.Labels[hostconfig.LabelRolloutRing])
	}

	st.ring = ""
	n = p.nodeSnapshot()
	if _, ok := n.Labels[hostconfig.LabelRolloutRing]; ok {
		t.Fatal("empty ring was published")
	}
}

func TestHostConfigBadComponentJSON(t *testing.T) {
	rep := sampleHostReport(t)
	p := NewStatusProvider(healthyInv())
	st := &hostConfigState{report: rep}
	bindHostConfig(p, st)
	st.noteAnnotations(map[string]string{
		hostconfig.AnnDesiredConfigHash: strings.Repeat("d", 64),
		hostconfig.AnnDesiredComponents: `{`,
	})
	c := mustHostConfigCond(t, p.nodeSnapshot(), hostconfig.ConditionHostConfig)
	if c.Status != corev1.ConditionFalse || c.Reason != "ConfigDrift" {
		t.Fatalf("%+v", c)
	}
}

func TestHostConfigStartDoesNotBlockOnProbe(t *testing.T) {
	p := NewStatusProvider(healthyInv())
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	ready := sampleHostReport(t)
	StartHostConfig(ctx, p, HostConfigLoop{
		Interval: time.Hour,
		Compute: func(context.Context) (hostconfig.Report, error) {
			<-release
			return ready, nil
		},
	})
	if time.Since(started) > time.Second {
		t.Fatal("StartHostConfig waited for the probe")
	}
	c := mustHostConfigCond(t, p.nodeSnapshot(), hostconfig.ConditionHostConfig)
	if c.Reason != "HostConfigPending" {
		t.Fatalf("startup condition %+v", c)
	}
	close(release)
}

func TestHostConfigAnnotationRecomputes(t *testing.T) {
	rep := sampleHostReport(t)
	var probes atomic.Int32
	ann := make(chan map[string]string, 1)
	p := NewStatusProvider(healthyInv())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartHostConfig(ctx, p, HostConfigLoop{
		Interval: time.Hour,
		Compute: func(context.Context) (hostconfig.Report, error) {
			probes.Add(1)
			return rep, nil
		},
		Annotations: ann,
	})
	waitFor(t, func() bool { return probes.Load() >= 1 })
	before := probes.Load()
	ann <- map[string]string{hostconfig.AnnDesiredConfigHash: rep.Hash}
	waitFor(t, func() bool {
		c, ok := conditionByType(p.nodeSnapshot().Status.Conditions, corev1.NodeConditionType(hostconfig.ConditionHostConfig))
		return ok && c.Status == corev1.ConditionTrue && c.Reason == "ConfigMatch"
	})
	waitFor(t, func() bool { return probes.Load() > before })
}

func TestWatchHostConfigAnnotationsReadsExistingNode(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name:        "mac-a",
		Annotations: map[string]string{hostconfig.AnnDesiredConfigHash: "abc"},
	}}
	cs := fake.NewSimpleClientset(node)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := WatchHostConfigAnnotations(ctx, cs, "mac-a")
	select {
	case got := <-ch:
		if got[hostconfig.AnnDesiredConfigHash] != "abc" {
			t.Fatalf("%v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watch did not emit the current node")
	}
}

func sampleHostReport(t *testing.T) hostconfig.Report {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "darwin-node")
	if err := os.WriteFile(bin, []byte("binary-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := hostconfig.Fingerprint(context.Background(), hostconfig.Input{
		BinaryPath:        bin,
		SupervisorEnabled: true,
		SupervisorBinary:  bin,
		WireMajor:         "1",
		GuestProtoMin:     1,
		GuestProtoMax:     1,
		Probe: hostconfig.Static{
			Invariants: map[string]string{"pmset.sleep": "0"},
			OSBuild:    "24E263",
			OSVersion:  "15.4.1",
		},
		Agent: hostconfig.AgentConfig{MaxVMs: 2, NetworkMode: "nat", VMNetwork: "nat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustHostConfigCond(t *testing.T, n *corev1.Node, typ string) corev1.NodeCondition {
	t.Helper()
	c, ok := conditionByType(n.Status.Conditions, corev1.NodeConditionType(typ))
	if !ok {
		t.Fatalf("missing condition %s", typ)
	}
	return c
}

func assertLabelValues(t *testing.T, n *corev1.Node) {
	t.Helper()
	for k, v := range n.Labels {
		if strings.HasPrefix(k, "darwin.node/config-hash") || strings.HasPrefix(k, "darwin.node/host-os-") ||
			k == hostconfig.LabelAgentVersion || k == hostconfig.LabelSupervisorWire || k == hostconfig.LabelRolloutRing || k == hostconfig.LabelConfigHash {
			if errs := validation.IsValidLabelValue(v); len(errs) > 0 || len(v) > 63 {
				t.Fatalf("label %s=%q: %v", k, v, errs)
			}
		}
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}
