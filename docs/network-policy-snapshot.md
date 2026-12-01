# Network policy snapshot

darwin-node v1 networking is egress-only. A pod scheduled here has no
cluster-routable address and is not a Service backend. With
`--vm-network=userspace`, the guest's Ethernet frames are terminated
inside that pod's `darwin-vm-supervisor`, not in the `darwin-node`
process. This document is the control-plane
contract: the `NetPolicySnapshot` the node agent pushes, and the
Warning recorded when something in the cluster still treats the pod as
an ingress target.

The node agent pushes each snapshot on `ctrl.sock` when
`--vm-network=userspace`. The gateway replaces `Policy` and `Cluster`
under one admission lock, then closes host sockets for flows the new
snapshot disallows. See [netpolicy-push.md](netpolicy-push.md) and
[egress-gateway.md](egress-gateway.md). Compiling a snapshot and
emitting the Warning do not attach a virtual NIC. `--vm-network=nat`
does not compile or push.

## Egress-only pod

Guests dial out. Nothing in the cluster dials in.

- There is no cluster pod IP. `kubectl get endpoints` will not show a
  darwin-node pod as a ready address for a Service that selects it.
- The pod is not a backend. kube-proxy, Ingress, and NetworkPolicy
  ingress rules do not deliver packets to the guest.
- When a Service selector matches a pod on this node, or a
  NetworkPolicy with at least one ingress rule selects one, the agent
  writes a Warning. Reason `EgressOnlyNodeV1`. Message:
  `darwin-node v1 pods are egress-only and cannot serve as Service ingress backends`.
  The event's related object is that Service or NetworkPolicy. The pod
  is still admitted. The same pair is not warned again until the match
  goes away and comes back.
- A NetworkPolicy that only isolates ingress (`policyTypes: [Ingress]`
  and an empty `ingress` list) does not warn. A policy whose
  `policyTypes` is only `Egress` does not warn, even if an `ingress`
  list is also present.

## What the supervisor enforces

With `--vm-network=userspace`, `pkg/supervisor/netgw` enforces the rules
below. Linux tests cover `AllowGuest` and a fake guest over a socketpair.
A real Apple guest is still a Mac Mini check; see
[egress-gateway.md](egress-gateway.md).

1. No L2 or L3 path between slot 0 and slot 1. Each slot has its own
   socketpair and its own supervisor process.
2. Drop a frame whose source MAC is not the slot MAC, whose EtherType
   is not IPv4 (`0x0800`) or ARP (`0x0806`), or whose IPv4 source is not
   the address assigned to the slot. `0.0.0.0` is allowed only as the
   source of DHCP DISCOVER and REQUEST. IPv6 (`0x86DD`) and 802.1Q are
   dropped. Unsolicited inbound is dropped.
3. Drop traffic to `127.0.0.0/8`, `0.0.0.0/8`, and `::1`, and to every
   address configured on the Mac. The synthetic gateway `100.64.0.1` is
   in `100.64.0.0/10` and is closed except UDP 67, UDP 53, and TCP 53.
   Those three exceptions are fixed; they are not entries in the snapshot.
4. Drop traffic to `169.254.0.0/16`, `fe80::/10`, `224.0.0.0/4`,
   `255.255.255.255`, `ff00::/8`, `10.0.0.0/8`, `172.16.0.0/12`,
   `192.168.0.0/16`, and `100.64.0.0/10` unless the pod's compiled
   policy or the service allowlist says otherwise. `fc00::/7` is not in
   this list.
5. No host-port hairpin from one slot into the other. That follows from
   the host-address drop.
6. The resolver at `100.64.0.1:53` answers `*.svc.cluster.local` from
   `cluster_dns_records` and refuses an upstream answer whose address is
   in the deny list. A dial is checked against the address it uses, so
   a guest that asks `8.8.8.8` directly does not escape the check.
7. Each slot has its own connection ceiling (4096 entries is the
   working number), a 60 second UDP idle timeout, a 30 second TCP SYN
   timeout, and its own file-descriptor ceiling.

`AllowGuest` in `pkg/netpolicy` is the guest-dial half of rule 4:

- `allow-public` (no egress NetworkPolicy selects the pod) allows an
  address that is outside `denied_cidrs`. A ClusterIP, service port, and
  protocol that appear in `service_vip_map` are allowed even when that
  ClusterIP is inside a denied prefix. Dialing a backend pod IP directly
  is not.
- `deny` (one or more egress policies select the pod) allows a
  destination only when a `pod_egress_allow` rule matches the address,
  protocol, and port. An explicit rule wins over `denied_cidrs`,
  including `0.0.0.0/0` and `::/0`. A service VIP does not skip this.
- `AllowedForward` allows translation of an accepted VIP dial only to a
  backend listed for that same key.

## Snapshot

`pkg/netpolicy.Compile` builds one snapshot for one pod. `Compiler`
watches pods, namespaces, Services, Nodes, EndpointSlices, and
NetworkPolicies, waits `DefaultDebounce` (50ms) after the last change,
and sends a snapshot on `Snapshots()` only when the sha256 changes.
`Generation` starts at 1 for a pod and increases on each send. It is
not part of the hash. `Forward` publishes that channel to the supervised
runtime, which pushes each snapshot. Unchanged hashes are not sent.
The compiler counter is per process. After an agent restart the push
reads the supervisor's accepted generation and sends a generation above
that floor when the hash differs, so the generation on `ctrl.sock` can
be higher than the compiler's counter. See
[netpolicy-push.md](netpolicy-push.md).

```json
{
  "version": 1,
  "generation": 1,
  "hash": "<sha256 hex of the body below, excluding generation and hash>",
  "pod": {"namespace": "default", "name": "ci", "uid": "default/ci"},
  "cluster_dns_records": {
    "kube-dns.kube-system.svc.cluster.local": "10.96.0.10",
    "web.default.svc.cluster.local": "10.96.0.20"
  },
  "service_vip_map": {
    "10.96.0.20:80/TCP": [
      {"address": "10.244.1.5:8080", "kind": "pod"},
      {"address": "192.168.1.9:30080", "kind": "nodeport"}
    ]
  },
  "pod_egress_allow": {
    "mode": "allow-public",
    "rules": []
  },
  "denied_cidrs": ["0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "255.255.255.255/32", "::1/128", "fe80::/10", "ff00::/8"]
}
```

`version` is `1`.

`cluster_dns_records` maps `<service>.<namespace>.svc.cluster.local` to
the Service's primary ClusterIP. Headless Services (`clusterIP: None`),
ExternalName Services, and Services that do not have a ClusterIP yet are
omitted. A Service named `kube-dns` or `coredns` is included by that
same rule; there is no extra alias. The cluster domain defaults to
`cluster.local`. Dual-stack DNS (the secondary ClusterIP) is not in v1.
Every ClusterIP is present in `service_vip_map`.

`service_vip_map` keys are `ClusterIP:port/PROTO`, with IPv6 in
brackets (`[2001:db8::20]:80/TCP`). The value is the ready
EndpointSlice backends for that Service port. The port number on a
`pod` backend is the endpoint port, which is the target port. A nil
ready condition counts as ready. Terminating endpoints are left out.
The first address on an endpoint is the one that is used, and it has
to be the same family as the ClusterIP. A `nodeport` backend is each
Node `InternalIP` plus `spec.ports[].nodePort`, and only for a NodePort
or LoadBalancer Service that already has a ready pod backend. An empty
backend list is omitted rather than published as a black hole.

`pod_egress_allow.mode` is `allow-public` or `deny`. The rules are the
union of every egress NetworkPolicy that selects the pod. Order does
not matter; the compiler sorts them.

- `policyTypes` containing `Egress` means the policy isolates egress.
  An empty `egress` list then adds no allows. That is deny-all when it
  is the only matching policy.
- When `policyTypes` is empty, egress is isolated only if the `egress`
  list is non-empty. An empty `egress` list without `policyTypes` does
  not isolate egress. Kubernetes requires `policyTypes: ["Egress"]` for
  a deny-all egress policy, and the compiler follows that.
- An `egress` entry with an empty `to` allows every destination
  (`0.0.0.0/0` and `::/0`). An empty `ports` list allows every protocol
  and port. A port entry that omits `protocol` is TCP. A port entry that
  omits `port` allows every port of that protocol.
- `ipBlock.cidr` is masked. `ipBlock.except` has to sit inside that
  prefix or the peer is dropped. An except prefix equal to the CIDR
  drops the peer. `ipBlock` combined with a pod or namespace selector
  is dropped. A peer with no fields is dropped.
- `podSelector` without `namespaceSelector` is the policy's namespace.
  `namespaceSelector` matches namespace labels; a missing Namespace
  object has empty labels, so only an empty selector matches it.
  Both selectors together are the intersection. Selected pods
  contribute their `status.podIPs` as `/32` or `/128`. A pod with no
  status IP contributes the first address of an EndpointSlice whose
  `targetRef` is that pod.
- A numeric port applies to every selected peer. A named port is
  resolved from the destination pod's container, init container, and
  ephemeral container ports, and only for the same protocol. Named
  ports do not apply to an `ipBlock`. `endPort` is inclusive and must
  be greater than or equal to `port`. A bad port is skipped. If that
  leaves the rule with no usable port, the rule allows nothing.
- Ports from several policies are a union. A second policy that
  allows nothing does not subtract.

`denied_cidrs` is the fixed list in the example. It is copied into
every snapshot.

## RBAC

`deploy/helm/darwin-node` grants these verbs on the ClusterRole when
`rbac.identity` is `serviceaccount`:

| Resource | API group | Verbs |
|---|---|---|
| pods | (core) | get, list, watch (already required for the pod informer) |
| services | (core) | get, list, watch (already required for service environment) |
| endpointslices | discovery.k8s.io | get, list, watch |
| networkpolicies | networking.k8s.io | get, list, watch |
| namespaces | (core) | get, list, watch |
| nodes | (core) | list and watch added beside get, create, update, patch |

`rbac.identity=node` is the chart default and still renders no Role.
Services may already be allowed by the Node authorizer. EndpointSlices,
NetworkPolicies, and namespace label reads are not granted by this
chart in that mode. A node-identity install that compiles snapshots
needs an additional binding; that binding is not in this chart.

Before the compiler starts, the agent lists pods, namespaces, services,
nodes, endpointslices, and network policies with `limit=1`. `Forbidden`
or `Unauthorized` is logged once, recorded as event `NetPolicyRBAC`,
and the compiler is not started. Userspace gateways then stay on the
built-in default deny. Any other probe error is logged and the compiler
still starts.

## Tests

`pkg/netpolicy` is pure and runs on Linux. The compiler test uses a
fake client and an informer. The provider test records the Warning
against a fake apiserver and checks that `CreatePod` still accepts the
pod. The push and the gateway are covered by the Linux tests named in
[netpolicy-push.md](netpolicy-push.md). A real guest is the Mac Mini
check in [egress-gateway.md](egress-gateway.md).
