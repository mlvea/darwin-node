package netpolicy

import (
	"sort"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// IngressMatch is one Service or NetworkPolicy that expects a pod to
// accept traffic. v1 cannot do that; the provider warns instead of
// rejecting the pod.
type IngressMatch struct {
	Kind      string
	Namespace string
	Name      string
	UID       string
}

// IngressSelections lists Services whose selector matches pod and
// NetworkPolicies whose ingress rules select it. An empty Service
// selector does not match. A policy with no ingress rules does not
// match, and neither does a policy whose policyTypes omit Ingress.
// The result is sorted and contains no duplicates.
func IngressSelections(pod *corev1.Pod, services []*corev1.Service, policies []*networkingv1.NetworkPolicy) []IngressMatch {
	if pod == nil {
		return nil
	}
	var out []IngressMatch
	seen := map[string]struct{}{}
	add := func(kind, ns, name, uid string) {
		key := kind + "\x00" + ns + "\x00" + name + "\x00" + uid
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, IngressMatch{Kind: kind, Namespace: ns, Name: name, UID: uid})
	}
	for _, svc := range services {
		if serviceSelectsPod(svc, pod) {
			add("Service", svc.Namespace, svc.Name, string(svc.UID))
		}
	}
	for _, policy := range policies {
		if ingressPolicySelectsPod(policy, pod) {
			add("NetworkPolicy", policy.Namespace, policy.Name, string(policy.UID))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].UID < out[j].UID
	})
	return out
}

func serviceSelectsPod(svc *corev1.Service, pod *corev1.Pod) bool {
	if svc == nil || pod == nil || svc.Namespace != pod.Namespace {
		return false
	}
	if len(svc.Spec.Selector) == 0 {
		return false
	}
	return labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(pod.Labels))
}

func ingressPolicySelectsPod(policy *networkingv1.NetworkPolicy, pod *corev1.Pod) bool {
	if policy == nil || pod == nil || len(policy.Spec.Ingress) == 0 || !affectsIngress(policy) {
		return false
	}
	return policySelectsPod(policy, pod)
}
