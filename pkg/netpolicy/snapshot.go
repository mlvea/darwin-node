package netpolicy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
)

// SchemaVersion is the JSON schema of Snapshot. Bump it when a decoder
// would misread an older payload.
const SchemaVersion = 1

// Egress modes. Empty rules mean opposite things, so the mode is part of
// the payload: allow-public is the default when no egress NetworkPolicy
// selects the pod, and deny is the isolation switch when one does.
const (
	EgressAllowPublic = "allow-public"
	EgressDeny        = "deny"
)

// Backend kinds in a service VIP map entry.
const (
	BackendPod      = "pod"
	BackendNodePort = "nodeport"
)

// SyntheticGateway is the userspace stack's address inside the guest.
// denied_cidrs includes 100.64.0.0/10, which contains this address.
// GatewayExceptions are the only packets a supervisor may accept to it.
// They are not copied into the snapshot; every supervisor applies them.
const SyntheticGateway = "100.64.0.1"

// GatewayPort is one hole in the synthetic-gateway blackhole.
type GatewayPort struct {
	Protocol string
	Port     int32
}

// GatewayExceptions are DHCP and DNS on the synthetic gateway.
// The slice is part of the v1 contract; do not mutate it.
var GatewayExceptions = []GatewayPort{
	{Protocol: "UDP", Port: 67},
	{Protocol: "UDP", Port: 53},
	{Protocol: "TCP", Port: 53},
}

// Snapshot is the document pushed, later, to one pod's supervisor.
// Generation counts emitted documents for that pod. Hash is sha256 of the
// canonical body and does not cover Generation or itself.
type Snapshot struct {
	Version     int           `json:"version"`
	Generation  int64         `json:"generation"`
	Hash        string        `json:"hash"`
	Pod         PodRef        `json:"pod"`
	ClusterDNS  DNSRecords    `json:"cluster_dns_records"`
	ServiceVIPs ServiceVIPMap `json:"service_vip_map"`
	Egress      EgressAllow   `json:"pod_egress_allow"`
	DeniedCIDRs []string      `json:"denied_cidrs"`
}

// PodRef identifies the pod the egress rules were compiled for.
type PodRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid,omitempty"`
}

// DNSRecord is one *.svc.cluster.local name and its primary ClusterIP.
type DNSRecord struct {
	Name      string `json:"name"`
	ClusterIP string `json:"cluster_ip"`
}

// DNSRecords encodes as a JSON object, name to ClusterIP.
type DNSRecords []DNSRecord

func (d DNSRecords) MarshalJSON() ([]byte, error) {
	obj := make(map[string]string, len(d))
	for _, rec := range d {
		obj[rec.Name] = rec.ClusterIP
	}
	return json.Marshal(obj)
}

func (d *DNSRecords) UnmarshalJSON(b []byte) error {
	if d == nil {
		return errors.New("netpolicy: nil DNSRecords")
	}
	if string(b) == "null" {
		*d = DNSRecords{}
		return nil
	}
	var obj map[string]string
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	names := make([]string, 0, len(obj))
	for name := range obj {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(DNSRecords, 0, len(names))
	for _, name := range names {
		out = append(out, DNSRecord{Name: name, ClusterIP: obj[name]})
	}
	*d = out
	return nil
}

// Backend is one dial target for a translated service port.
type Backend struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

// ServiceVIP is one ClusterIP:port/protocol and its ready backends.
type ServiceVIP struct {
	Key       string    `json:"-"`
	ClusterIP string    `json:"-"`
	Port      int32     `json:"-"`
	Protocol  string    `json:"-"`
	Backends  []Backend `json:"-"`
}

// ServiceVIPMap encodes as a JSON object. The key is ClusterIP:port/PROTO,
// with IPv6 addresses in brackets.
type ServiceVIPMap []ServiceVIP

func (m ServiceVIPMap) MarshalJSON() ([]byte, error) {
	obj := make(map[string][]Backend, len(m))
	for _, vip := range m {
		backs := vip.Backends
		if backs == nil {
			backs = []Backend{}
		}
		obj[vip.Key] = backs
	}
	return json.Marshal(obj)
}

func (m *ServiceVIPMap) UnmarshalJSON(b []byte) error {
	if m == nil {
		return errors.New("netpolicy: nil ServiceVIPMap")
	}
	if string(b) == "null" {
		*m = ServiceVIPMap{}
		return nil
	}
	var obj map[string][]Backend
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(ServiceVIPMap, 0, len(keys))
	for _, key := range keys {
		ip, port, proto, ok := parseVIPKey(key)
		if !ok {
			return errors.New("netpolicy: bad service vip key " + key)
		}
		out = append(out, ServiceVIP{
			Key: key, ClusterIP: ip, Port: port, Protocol: proto, Backends: obj[key],
		})
	}
	*m = out
	return nil
}

// EgressAllow is the pod's compiled NetworkPolicy egress.
type EgressAllow struct {
	Mode  string      `json:"mode"`
	Rules []AllowRule `json:"rules"`
}

// AllowRule is one CIDR, optional except list, protocol, and ports.
// An empty Protocol means every protocol. Empty Ports means every port
// of that protocol.
type AllowRule struct {
	CIDR     string      `json:"cidr"`
	Except   []string    `json:"except,omitempty"`
	Protocol string      `json:"protocol,omitempty"`
	Ports    []PortRange `json:"ports,omitempty"`
}

// PortRange is inclusive. EndPort is omitted for a single port.
type PortRange struct {
	Port    int32 `json:"port"`
	EndPort int32 `json:"end_port,omitempty"`
}

// defaultDeniedCIDRs is invariant 4 plus the static host blackholes from
// invariant 3 (loopback, this-host unspecified, and ::1). The supervisor
// also drops the Mac's own interface addresses; those are learned on the
// host and are not part of this list. fc00::/7 is not denied in v1.
var defaultDeniedCIDRs = []string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"224.0.0.0/4",
	"255.255.255.255/32",
	"::1/128",
	"fe80::/10",
	"ff00::/8",
}

// DefaultDeniedCIDRs returns a copy of the v1 deny list.
func DefaultDeniedCIDRs() []string {
	out := make([]string, len(defaultDeniedCIDRs))
	copy(out, defaultDeniedCIDRs)
	return out
}

type hashBody struct {
	Version     int           `json:"version"`
	Pod         PodRef        `json:"pod"`
	ClusterDNS  DNSRecords    `json:"cluster_dns_records"`
	ServiceVIPs ServiceVIPMap `json:"service_vip_map"`
	Egress      EgressAllow   `json:"pod_egress_allow"`
	DeniedCIDRs []string      `json:"denied_cidrs"`
}

// SumHash sets Hash to the sha256 of the canonical body. Generation is
// not part of the hash. Call it after filling the snapshot and before
// ValidateWire or a ctrl.sock push.
func (s *Snapshot) SumHash() {
	if s == nil {
		return
	}
	s.setHash()
}

func (s *Snapshot) setHash() {
	if s == nil {
		return
	}
	body, err := json.Marshal(hashBody{
		Version:     s.Version,
		Pod:         s.Pod,
		ClusterDNS:  s.ClusterDNS,
		ServiceVIPs: s.ServiceVIPs,
		Egress:      s.Egress,
		DeniedCIDRs: s.DeniedCIDRs,
	})
	if err != nil {
		s.Hash = ""
		return
	}
	sum := sha256.Sum256(body)
	s.Hash = hex.EncodeToString(sum[:])
}

func emptyRules() []AllowRule {
	return []AllowRule{}
}
