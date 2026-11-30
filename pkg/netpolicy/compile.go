package netpolicy

import (
	"errors"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

// ErrNilPod is returned when Compile is asked for no pod.
var ErrNilPod = errors.New("netpolicy: nil pod")

// World is the cluster view Compile reads. Nil slices are empty.
// Objects are not mutated.
type World struct {
	Pods            []*corev1.Pod
	Namespaces      []*corev1.Namespace
	Services        []*corev1.Service
	EndpointSlices  []*discoveryv1.EndpointSlice
	NetworkPolicies []*networkingv1.NetworkPolicy
	Nodes           []*corev1.Node
}

// Compile builds the snapshot for pod. Generation is 0; Compiler assigns
// a generation when it emits. The same inputs produce the same Hash,
// independent of slice order.
func Compile(pod *corev1.Pod, world World, opt Options) (Snapshot, error) {
	if pod == nil {
		return Snapshot{}, ErrNilPod
	}
	rules, mode := compileEgress(pod, world)
	if rules == nil {
		rules = emptyRules()
	}
	snap := Snapshot{
		Version: SchemaVersion,
		Pod: PodRef{
			Namespace: pod.Namespace,
			Name:      pod.Name,
			UID:       string(pod.UID),
		},
		ClusterDNS:  compileDNS(world.Services, opt.ClusterDomain),
		ServiceVIPs: compileVIPs(world.Services, world.EndpointSlices, world.Nodes),
		Egress: EgressAllow{
			Mode:  mode,
			Rules: rules,
		},
		DeniedCIDRs: DefaultDeniedCIDRs(),
	}
	if snap.ClusterDNS == nil {
		snap.ClusterDNS = DNSRecords{}
	}
	if snap.ServiceVIPs == nil {
		snap.ServiceVIPs = ServiceVIPMap{}
	}
	snap.setHash()
	return snap, nil
}

func clusterDomain(domain string) string {
	domain = strings.Trim(strings.TrimSpace(domain), ".")
	if domain == "" {
		return "cluster.local"
	}
	return domain
}
