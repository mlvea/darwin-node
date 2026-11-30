package netpolicy

import (
	"net/netip"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// compileEgress returns the allow rules and the mode. Kubernetes treats
// NetworkPolicy as an additive allow list once any egress policy selects
// the pod. An empty egress list does not isolate egress unless
// policyTypes contains Egress; that is how a deny-all policy is written.
func compileEgress(pod *corev1.Pod, world World) ([]AllowRule, string) {
	var selected []*networkingv1.NetworkPolicy
	for _, policy := range world.NetworkPolicies {
		if !affectsEgress(policy) || !policySelectsPod(policy, pod) {
			continue
		}
		selected = append(selected, policy)
	}
	if len(selected) == 0 {
		return emptyRules(), EgressAllowPublic
	}
	builder := newRuleBuilder()
	for _, policy := range selected {
		for _, rule := range policy.Spec.Egress {
			addEgressRule(builder, rule, policy.Namespace, world)
		}
	}
	return builder.finish(), EgressDeny
}

func affectsEgress(policy *networkingv1.NetworkPolicy) bool {
	if policy == nil {
		return false
	}
	if len(policy.Spec.PolicyTypes) > 0 {
		for _, kind := range policy.Spec.PolicyTypes {
			if kind == networkingv1.PolicyTypeEgress {
				return true
			}
		}
		return false
	}
	return len(policy.Spec.Egress) > 0
}

func affectsIngress(policy *networkingv1.NetworkPolicy) bool {
	if policy == nil {
		return false
	}
	if len(policy.Spec.PolicyTypes) == 0 {
		return true
	}
	for _, kind := range policy.Spec.PolicyTypes {
		if kind == networkingv1.PolicyTypeIngress {
			return true
		}
	}
	return false
}

func policySelectsPod(policy *networkingv1.NetworkPolicy, pod *corev1.Pod) bool {
	if policy == nil || pod == nil || policy.Namespace != pod.Namespace {
		return false
	}
	selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
	if err != nil {
		return false
	}
	return selector.Matches(labels.Set(pod.Labels))
}

type portSpec struct {
	proto    string
	allPorts bool
	ranges   []PortRange
	named    string
}

func compilePortSpecs(ports []networkingv1.NetworkPolicyPort) (specs []portSpec, all bool) {
	if len(ports) == 0 {
		return nil, true
	}
	for _, port := range ports {
		raw := ""
		if port.Protocol != nil {
			raw = string(*port.Protocol)
		}
		proto, ok := canonicalProto(raw, true)
		if !ok {
			continue
		}
		if port.Port == nil {
			specs = append(specs, portSpec{proto: proto, allPorts: true})
			continue
		}
		if port.Port.Type == intstr.String {
			if port.EndPort != nil || port.Port.StrVal == "" {
				continue
			}
			specs = append(specs, portSpec{proto: proto, named: port.Port.StrVal})
			continue
		}
		start := port.Port.IntVal
		if !validPort(start) {
			continue
		}
		span := PortRange{Port: start}
		if port.EndPort != nil {
			if !validPort(*port.EndPort) || *port.EndPort < start {
				continue
			}
			if *port.EndPort != start {
				span.EndPort = *port.EndPort
			}
		}
		specs = append(specs, portSpec{proto: proto, ranges: []PortRange{span}})
	}
	return specs, false
}

func validPort(port int32) bool {
	return port >= 1 && port <= 65535
}

type dest struct {
	cidr   string
	except []string
}

func addEgressRule(builder *ruleBuilder, rule networkingv1.NetworkPolicyEgressRule, policyNS string, world World) {
	specs, all := compilePortSpecs(rule.Ports)
	if len(rule.To) == 0 {
		addDestinations(builder, []dest{{cidr: "0.0.0.0/0"}, {cidr: "::/0"}}, specs, all, nil)
		return
	}
	for _, peer := range rule.To {
		if peer.IPBlock != nil && (peer.PodSelector != nil || peer.NamespaceSelector != nil) {
			continue
		}
		if peer.IPBlock != nil {
			cidr, except, ok := canonicalizeIPBlock(peer.IPBlock)
			if !ok || exceptCoversAll(cidr, except) {
				continue
			}
			addDestinations(builder, []dest{{cidr: cidr, except: except}}, specs, all, nil)
			continue
		}
		if peer.PodSelector == nil && peer.NamespaceSelector == nil {
			continue
		}
		for _, pod := range matchPeerPods(peer, policyNS, world) {
			for _, prefix := range peerPrefixes(pod, world) {
				addDestinations(builder, []dest{{cidr: prefix}}, specs, all, pod)
			}
		}
	}
}

func addDestinations(builder *ruleBuilder, dests []dest, specs []portSpec, all bool, pod *corev1.Pod) {
	if all {
		for _, dest := range dests {
			builder.add(dest.cidr, dest.except, "", nil, true)
		}
		return
	}
	for _, spec := range specs {
		switch {
		case spec.named != "":
			if pod == nil {
				continue
			}
			for _, port := range namedPorts(pod, spec.named, spec.proto) {
				for _, dest := range dests {
					builder.add(dest.cidr, dest.except, spec.proto, []PortRange{{Port: port}}, false)
				}
			}
		case spec.allPorts:
			for _, dest := range dests {
				builder.add(dest.cidr, dest.except, spec.proto, nil, true)
			}
		default:
			for _, dest := range dests {
				builder.add(dest.cidr, dest.except, spec.proto, spec.ranges, false)
			}
		}
	}
}

func canonicalizeIPBlock(block *networkingv1.IPBlock) (string, []string, bool) {
	if block == nil {
		return "", nil, false
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(block.CIDR))
	if err != nil {
		return "", nil, false
	}
	prefix = prefix.Masked()
	if !prefix.IsValid() {
		return "", nil, false
	}
	except := make([]string, 0, len(block.Except))
	seen := map[string]struct{}{}
	for _, raw := range block.Except {
		ex, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return "", nil, false
		}
		ex = ex.Masked()
		if !ex.IsValid() || !prefixContainsPrefix(prefix, ex) {
			return "", nil, false
		}
		s := ex.String()
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		except = append(except, s)
	}
	sort.Strings(except)
	if len(except) == 0 {
		except = nil
	}
	return prefix.String(), except, true
}

func prefixContainsPrefix(outer, inner netip.Prefix) bool {
	outer = outer.Masked()
	inner = inner.Masked()
	if !outer.IsValid() || !inner.IsValid() || outer.Bits() > inner.Bits() {
		return false
	}
	return outer.Contains(inner.Addr())
}

func exceptCoversAll(cidr string, except []string) bool {
	outer, err := netip.ParsePrefix(cidr)
	if err != nil {
		return true
	}
	outer = outer.Masked()
	for _, raw := range except {
		inner, err := netip.ParsePrefix(raw)
		if err != nil {
			continue
		}
		inner = inner.Masked()
		if inner.Bits() == outer.Bits() && inner.Addr().Compare(outer.Addr()) == 0 {
			return true
		}
	}
	return false
}

func matchPeerPods(peer networkingv1.NetworkPolicyPeer, policyNS string, world World) []*corev1.Pod {
	var namespaceSel labels.Selector
	if peer.NamespaceSelector != nil {
		selector, err := metav1.LabelSelectorAsSelector(peer.NamespaceSelector)
		if err != nil {
			return nil
		}
		namespaceSel = selector
	}
	var podSel labels.Selector
	if peer.PodSelector != nil {
		selector, err := metav1.LabelSelectorAsSelector(peer.PodSelector)
		if err != nil {
			return nil
		}
		podSel = selector
	}
	nsLabels := make(map[string]map[string]string, len(world.Namespaces))
	for _, ns := range world.Namespaces {
		if ns == nil {
			continue
		}
		nsLabels[ns.Name] = ns.Labels
	}
	var out []*corev1.Pod
	for _, pod := range world.Pods {
		if pod == nil {
			continue
		}
		if namespaceSel == nil {
			if pod.Namespace != policyNS {
				continue
			}
		} else if !namespaceSel.Matches(labels.Set(nsLabels[pod.Namespace])) {
			continue
		}
		if podSel != nil && !podSel.Matches(labels.Set(pod.Labels)) {
			continue
		}
		out = append(out, pod)
	}
	return out
}

func peerPrefixes(pod *corev1.Pod, world World) []string {
	ips := podStatusIPs(pod)
	if len(ips) == 0 {
		ips = endpointIPsForPod(pod, world.EndpointSlices)
	}
	seen := map[string]struct{}{}
	var out []string
	for _, ip := range ips {
		prefix, ok := hostPrefix(ip)
		if !ok {
			continue
		}
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
	}
	sort.Strings(out)
	return out
}

func podStatusIPs(pod *corev1.Pod) []string {
	if pod == nil {
		return nil
	}
	var ips []string
	for _, ip := range pod.Status.PodIPs {
		if strings.TrimSpace(ip.IP) != "" {
			ips = append(ips, ip.IP)
		}
	}
	if len(ips) == 0 && strings.TrimSpace(pod.Status.PodIP) != "" {
		ips = append(ips, pod.Status.PodIP)
	}
	return ips
}

func endpointIPsForPod(pod *corev1.Pod, slices []*discoveryv1.EndpointSlice) []string {
	if pod == nil {
		return nil
	}
	var ips []string
	for _, slice := range slices {
		if slice == nil {
			continue
		}
		for _, ep := range slice.Endpoints {
			if !endpointTargetsPod(ep, pod, slice.Namespace) || len(ep.Addresses) == 0 {
				continue
			}
			ips = append(ips, ep.Addresses[0])
		}
	}
	return ips
}

func endpointTargetsPod(ep discoveryv1.Endpoint, pod *corev1.Pod, sliceNS string) bool {
	ref := ep.TargetRef
	if ref == nil || pod == nil {
		return false
	}
	if ref.Kind != "" && ref.Kind != "Pod" {
		return false
	}
	if ref.Name != pod.Name {
		return false
	}
	if ref.UID != "" && pod.UID != "" && ref.UID != pod.UID {
		return false
	}
	ns := ref.Namespace
	if ns == "" {
		ns = sliceNS
	}
	return ns == "" || ns == pod.Namespace
}

func namedPorts(pod *corev1.Pod, name, proto string) []int32 {
	if pod == nil || name == "" {
		return nil
	}
	var found []int32
	scan := func(ports []corev1.ContainerPort) {
		for _, port := range ports {
			if port.Name != name || !validPort(port.ContainerPort) {
				continue
			}
			got, ok := canonicalProto(string(port.Protocol), true)
			if !ok || got != proto {
				continue
			}
			found = append(found, port.ContainerPort)
		}
	}
	for _, container := range pod.Spec.InitContainers {
		scan(container.Ports)
	}
	for _, container := range pod.Spec.Containers {
		scan(container.Ports)
	}
	for _, container := range pod.Spec.EphemeralContainers {
		scan(container.Ports)
	}
	sort.Slice(found, func(i, j int) bool { return found[i] < found[j] })
	out := make([]int32, 0, len(found))
	var prev int32
	for i, port := range found {
		if i > 0 && port == prev {
			continue
		}
		prev = port
		out = append(out, port)
	}
	return out
}

type ruleKey struct {
	cidr   string
	except string
	proto  string
}

type ruleBuilder struct {
	groups map[ruleKey]*builtRule
	order  []ruleKey
}

type builtRule struct {
	rule AllowRule
	all  bool
}

func newRuleBuilder() *ruleBuilder {
	return &ruleBuilder{groups: map[ruleKey]*builtRule{}}
}

func (b *ruleBuilder) add(cidr string, except []string, proto string, ports []PortRange, allPorts bool) {
	if b == nil || cidr == "" {
		return
	}
	exceptCopy := append([]string(nil), except...)
	key := ruleKey{cidr: cidr, except: strings.Join(exceptCopy, ","), proto: proto}
	cur, ok := b.groups[key]
	if !ok {
		cur = &builtRule{rule: AllowRule{CIDR: cidr, Except: exceptCopy, Protocol: proto}}
		b.groups[key] = cur
		b.order = append(b.order, key)
	}
	if allPorts {
		cur.all = true
		cur.rule.Ports = nil
		return
	}
	if cur.all {
		return
	}
	cur.rule.Ports = append(cur.rule.Ports, ports...)
}

func (b *ruleBuilder) finish() []AllowRule {
	if b == nil || len(b.order) == 0 {
		return emptyRules()
	}
	rules := make([]AllowRule, 0, len(b.order))
	for _, key := range b.order {
		cur := b.groups[key]
		if !cur.all {
			cur.rule.Ports = dedupePorts(cur.rule.Ports)
		}
		rules = append(rules, cur.rule)
	}
	sort.Slice(rules, func(i, j int) bool {
		return ruleSortKey(rules[i]) < ruleSortKey(rules[j])
	})
	return rules
}

func dedupePorts(ports []PortRange) []PortRange {
	if len(ports) == 0 {
		return nil
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Port == ports[j].Port {
			return ports[i].EndPort < ports[j].EndPort
		}
		return ports[i].Port < ports[j].Port
	})
	out := make([]PortRange, 0, len(ports))
	for _, port := range ports {
		if len(out) > 0 && out[len(out)-1] == port {
			continue
		}
		out = append(out, port)
	}
	return out
}

func ruleSortKey(rule AllowRule) string {
	var b strings.Builder
	b.WriteString(rule.CIDR)
	b.WriteByte(0)
	b.WriteString(strings.Join(rule.Except, ","))
	b.WriteByte(0)
	b.WriteString(rule.Protocol)
	b.WriteByte(0)
	for _, port := range rule.Ports {
		b.WriteString(strconv.FormatInt(int64(port.Port), 10))
		b.WriteByte('-')
		b.WriteString(strconv.FormatInt(int64(port.EndPort), 10))
		b.WriteByte(',')
	}
	return b.String()
}
