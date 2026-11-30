package provider

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
)

func TestEgressOnlyConsiderDedupesAndDoesNotReject(t *testing.T) {
	env := newAdmitEnv(t, sidecar.NewMemory())
	env.p.cfg.NodeName = "mac-mini"
	pod := darwinPod("web")
	otherNode := darwinPod("away")
	otherNode.Spec.NodeName = "elsewhere"
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web", UID: "svc-1"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}
	emptySel := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "manual"},
		Spec:       corev1.ServiceSpec{},
	}
	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "in", UID: "np-1"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		},
	}
	denyIngress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "deny-in"},
		Spec: networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}
	egressOnly := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "eg"},
		Spec: networkingv1.NetworkPolicySpec{
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
		},
	}

	w := &egressWatch{p: env.p, seen: map[string]struct{}{}}
	if n := w.consider([]*corev1.Pod{pod, otherNode}, []*corev1.Service{svc, emptySel}, []*networkingv1.NetworkPolicy{ingress, denyIngress, egressOnly}); n != 2 {
		t.Fatalf("emitted %d, want service and ingress policy", n)
	}
	if n := w.consider([]*corev1.Pod{pod}, []*corev1.Service{svc}, []*networkingv1.NetworkPolicy{ingress}); n != 0 {
		t.Fatalf("second pass emitted %d", n)
	}
	if n := w.consider([]*corev1.Pod{pod}, nil, nil); n != 0 {
		t.Fatalf("clearing matches emitted %d", n)
	}
	svc.UID = "svc-2"
	if n := w.consider([]*corev1.Pod{pod}, []*corev1.Service{svc}, nil); n != 1 {
		t.Fatalf("recreated service emitted %d", n)
	}

	evs, err := env.kube.CoreV1().Events("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var warnings []corev1.Event
	for _, ev := range evs.Items {
		if ev.Reason == ReasonEgressOnlyNodeV1 {
			warnings = append(warnings, ev)
		}
	}
	if len(warnings) != 3 {
		t.Fatalf("events %d, want 3: %+v", len(warnings), warnings)
	}
	for _, ev := range warnings {
		if ev.Type != corev1.EventTypeWarning || ev.Message != EgressOnlyMessage || ev.InvolvedObject.Name != "web" {
			t.Fatalf("event %+v", ev)
		}
	}
	if err := env.p.CreatePod(context.Background(), pod.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	st, err := env.p.GetPodStatus(context.Background(), pod.Namespace, pod.Name)
	if err != nil {
		t.Fatal(err)
	}
	if st.Phase == corev1.PodFailed || st.Reason == ReasonEgressOnlyNodeV1 {
		t.Fatalf("warning path rejected the pod: phase=%s reason=%s message=%s", st.Phase, st.Reason, st.Message)
	}
}

func TestEgressOnlyWatchEmitsOneEvent(t *testing.T) {
	env := newAdmitEnv(t, nil)
	env.p.cfg.NodeName = "mac-mini"
	pod := darwinPod("web")
	if _, err := env.kube.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}
	if _, err := env.kube.CoreV1().Services("default").Create(context.Background(), svc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var syncs atomic.Int32
	stop := startEgressOnlyWarnings(ctx, env.p, env.kube, egressWatchConfig{
		Debounce: 10 * time.Millisecond,
		OnSync: func(int) {
			syncs.Add(1)
		},
	})
	defer stop()

	deadline := time.Now().Add(5 * time.Second)
	var got []corev1.Event
	for time.Now().Before(deadline) {
		evs, err := env.kube.CoreV1().Events("default").List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got = nil
		for _, ev := range evs.Items {
			if ev.Reason == ReasonEgressOnlyNodeV1 {
				got = append(got, ev)
			}
		}
		if len(got) == 1 && syncs.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(got) != 1 {
		t.Fatalf("watch events %+v after %d syncs", got, syncs.Load())
	}
	if got[0].Message != EgressOnlyMessage || got[0].Related == nil || got[0].Related.Kind != "Service" || got[0].Related.Name != "web" {
		t.Fatalf("event %+v related %+v", got[0], got[0].Related)
	}
	if !env.warn.saw(ReasonEgressOnlyNodeV1) {
		t.Fatal("provider recorder did not see the warning")
	}
}

func TestIngressSelectionsMatchProviderContract(t *testing.T) {
	pod := darwinPod("web")
	got := netpolicy.IngressSelections(pod, []*corev1.Service{{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "web", UID: "svc"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}}, nil)
	if len(got) != 1 || got[0].Kind != "Service" {
		t.Fatalf("selections %#v", got)
	}
}

func darwinPod(name string) *corev1.Pod {
	pod := testPod(name, corev1.PodSpec{
		NodeName:   "mac-mini",
		Containers: []corev1.Container{macosContainer("100m", "1Gi", "1")},
	})
	pod.Labels = map[string]string{"app": "web"}
	pod.UID = k8stypes.UID("uid-" + name)
	return pod
}
