package netpolicy

import (
	"net/netip"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
)

func compileDNS(services []*corev1.Service, domain string) DNSRecords {
	domain = clusterDomain(domain)
	recs := make(DNSRecords, 0, len(services))
	for _, svc := range services {
		ip := primaryClusterIP(svc)
		if ip == "" || svc.Name == "" || svc.Namespace == "" {
			continue
		}
		recs = append(recs, DNSRecord{
			Name:      svc.Name + "." + svc.Namespace + ".svc." + domain,
			ClusterIP: ip,
		})
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Name == recs[j].Name {
			return recs[i].ClusterIP < recs[j].ClusterIP
		}
		return recs[i].Name < recs[j].Name
	})
	return recs
}

func primaryClusterIP(svc *corev1.Service) string {
	ips := clusterIPs(svc)
	if len(ips) == 0 {
		return ""
	}
	return ips[0]
}

func clusterIPs(svc *corev1.Service) []string {
	if svc == nil {
		return nil
	}
	raw := make([]string, 0, 1+len(svc.Spec.ClusterIPs))
	if svc.Spec.ClusterIP != "" {
		raw = append(raw, svc.Spec.ClusterIP)
	}
	raw = append(raw, svc.Spec.ClusterIPs...)
	seen := map[string]struct{}{}
	var out []string
	for _, item := range raw {
		addr, ok := parseClusterIP(item)
		if !ok {
			continue
		}
		if _, ok := seen[addr]; ok {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func parseClusterIP(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, corev1.ClusterIPNone) {
		return "", false
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", false
	}
	return addr.Unmap().String(), true
}

func compileVIPs(services []*corev1.Service, slices []*discoveryv1.EndpointSlice, nodes []*corev1.Node) ServiceVIPMap {
	byService := indexSlices(slices)
	nodeIPs := nodeInternalIPs(nodes)
	vips := make(ServiceVIPMap, 0)
	for _, svc := range services {
		if svc == nil {
			continue
		}
		ips := clusterIPs(svc)
		if len(ips) == 0 {
			continue
		}
		matched := byService[svc.Namespace+"/"+svc.Name]
		for _, port := range svc.Spec.Ports {
			proto, ok := canonicalProto(string(port.Protocol), true)
			if !ok || !validPort(port.Port) {
				continue
			}
			for _, ip := range ips {
				backends := readyBackends(matched, ip, port, proto)
				if len(backends) > 0 && port.NodePort > 0 && nodePortType(svc.Spec.Type) && validPort(port.NodePort) {
					backends = append(backends, nodePortBackends(nodeIPs, ip, port.NodePort)...)
				}
				if len(backends) == 0 {
					continue
				}
				backends = dedupeBackends(backends)
				vips = append(vips, ServiceVIP{
					Key:       vipKey(ip, port.Port, proto),
					ClusterIP: ip,
					Port:      port.Port,
					Protocol:  proto,
					Backends:  backends,
				})
			}
		}
	}
	return mergeVIPs(vips)
}

func nodePortType(kind corev1.ServiceType) bool {
	return kind == corev1.ServiceTypeNodePort || kind == corev1.ServiceTypeLoadBalancer
}

func indexSlices(slices []*discoveryv1.EndpointSlice) map[string][]*discoveryv1.EndpointSlice {
	out := map[string][]*discoveryv1.EndpointSlice{}
	for _, slice := range slices {
		if slice == nil {
			continue
		}
		name := slice.Labels[discoveryv1.LabelServiceName]
		if name == "" || slice.Namespace == "" {
			continue
		}
		key := slice.Namespace + "/" + name
		out[key] = append(out[key], slice)
	}
	return out
}

func readyBackends(slices []*discoveryv1.EndpointSlice, clusterIP string, port corev1.ServicePort, proto string) []Backend {
	var out []Backend
	for _, slice := range slices {
		if slice == nil || !sliceFamily(slice, clusterIP) {
			continue
		}
		var targetPorts []int32
		for _, epPort := range slice.Ports {
			got, ok := matchEndpointPort(port, epPort, proto)
			if ok {
				targetPorts = append(targetPorts, got)
			}
		}
		if len(targetPorts) == 0 {
			continue
		}
		for _, ep := range slice.Endpoints {
			if !endpointReady(ep) || len(ep.Addresses) == 0 {
				continue
			}
			addr, ok := parseClusterIP(ep.Addresses[0])
			if !ok || !sameFamily(clusterIP, addr) {
				continue
			}
			for _, target := range targetPorts {
				out = append(out, Backend{Address: joinHostPort(addr, target), Kind: BackendPod})
			}
		}
	}
	return out
}

func sliceFamily(slice *discoveryv1.EndpointSlice, clusterIP string) bool {
	switch slice.AddressType {
	case discoveryv1.AddressTypeIPv4:
		return addrIs4(clusterIP)
	case discoveryv1.AddressTypeIPv6:
		return !addrIs4(clusterIP)
	default:
		return false
	}
}

func addrIs4(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	return addr.Unmap().Is4()
}

func sameFamily(a, b string) bool {
	return addrIs4(a) == addrIs4(b)
}

func matchEndpointPort(svc corev1.ServicePort, ep discoveryv1.EndpointPort, proto string) (int32, bool) {
	raw := ""
	if ep.Protocol != nil {
		raw = string(*ep.Protocol)
	}
	got, ok := canonicalProto(raw, true)
	if !ok || got != proto {
		return 0, false
	}
	name := ""
	if ep.Name != nil {
		name = *ep.Name
	}
	if name != svc.Name {
		return 0, false
	}
	if ep.Port == nil || !validPort(*ep.Port) {
		return 0, false
	}
	return *ep.Port, true
}

func endpointReady(ep discoveryv1.Endpoint) bool {
	if ep.Conditions.Terminating != nil && *ep.Conditions.Terminating {
		return false
	}
	if ep.Conditions.Ready != nil && !*ep.Conditions.Ready {
		return false
	}
	return true
}

func nodeInternalIPs(nodes []*corev1.Node) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, node := range nodes {
		if node == nil {
			continue
		}
		for _, addr := range node.Status.Addresses {
			if addr.Type != corev1.NodeInternalIP {
				continue
			}
			ip, ok := parseClusterIP(addr.Address)
			if !ok {
				continue
			}
			if _, ok := seen[ip]; ok {
				break
			}
			seen[ip] = struct{}{}
			out = append(out, ip)
			break
		}
	}
	sort.Strings(out)
	return out
}

func nodePortBackends(nodeIPs []string, clusterIP string, nodePort int32) []Backend {
	var out []Backend
	for _, ip := range nodeIPs {
		if !sameFamily(clusterIP, ip) {
			continue
		}
		out = append(out, Backend{Address: joinHostPort(ip, nodePort), Kind: BackendNodePort})
	}
	return out
}

func backendRank(kind string) int {
	switch kind {
	case BackendPod:
		return 0
	case BackendNodePort:
		return 1
	default:
		return 2
	}
}

func dedupeBackends(in []Backend) []Backend {
	sort.Slice(in, func(i, j int) bool {
		if in[i].Kind != in[j].Kind {
			return backendRank(in[i].Kind) < backendRank(in[j].Kind)
		}
		return in[i].Address < in[j].Address
	})
	out := make([]Backend, 0, len(in))
	for _, backend := range in {
		if len(out) > 0 && out[len(out)-1] == backend {
			continue
		}
		out = append(out, backend)
	}
	return out
}

func mergeVIPs(vips ServiceVIPMap) ServiceVIPMap {
	if len(vips) == 0 {
		return ServiceVIPMap{}
	}
	sort.Slice(vips, func(i, j int) bool { return vips[i].Key < vips[j].Key })
	out := make(ServiceVIPMap, 0, len(vips))
	for _, vip := range vips {
		if len(out) > 0 && out[len(out)-1].Key == vip.Key {
			prev := &out[len(out)-1]
			prev.Backends = dedupeBackends(append(prev.Backends, vip.Backends...))
			continue
		}
		out = append(out, vip)
	}
	return out
}
