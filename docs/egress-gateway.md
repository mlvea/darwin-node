# Userspace egress gateway

v1 networking for a darwin-node CI pod is egress-only. The pod has no
cluster-routable IP and is not a Service backend. `--vm-network=userspace`
turns that contract on. The default stays `--vm-network=nat`
(`VZNATNetworkDeviceAttachment`) until the Mac Mini checks below have
passed.

## Where frames are parsed

Each slot is a `darwin-node --role=supervisor` process. The guest NIC is
a `VZFileHandleNetworkDeviceAttachment` over one `SOCK_DGRAM` socketpair.
The VM holds one end. The supervisor holds the other and runs
`pkg/supervisor/netgw`: a gVisor netstack, a DHCP/ARP responder, an
embedded DNS server, and a dial-time policy gate. Outbound TCP and UDP
are NAT'd by dialing host sockets.

The node agent still receives a dup of the NIC descriptor over the
existing attach message. It must not read that descriptor while the
gateway is running. A read would steal datagrams from the gateway. The
agent process holds kubelet credentials, so it does not parse guest
Ethernet. `push_net_policy` on `ctrl.sock` installs a `NetPolicySnapshot`
into `Gateway.Policy` and `Gateway.Cluster`. The hello on that socket
reports the generation the gateway has already accepted when the
supervisor advertises `netpolicy`. A snapshot the gateway rejects fails
the pod. A dropped control connection stops the VM and is retried until
a snapshot is accepted. See
[netpolicy-push.md](netpolicy-push.md).

Slot 0 and slot 1 do not share a socketpair, a process, a bridge, or an
ARP table. The same guest address, `100.64.0.2`, is used in both slots.

## What the guest is offered

| Item | Value |
| --- | --- |
| Guest IPv4 | `100.64.0.2/24` |
| Gateway, DNS | `100.64.0.1` |
| Gateway MAC | `02:64:00:00:00:01` |
| DHCP | UDP/67, stable lease, not a MAC pool |
| DNS | UDP/TCP 53 on the gateway |
| Socket buffers | `SO_SNDBUF` and `SO_RCVBUF` requested at 4 MiB |

The lease does not depend on the guest MAC. Hundreds of boots with fresh
MACs all get `100.64.0.2`. Anti-spoofing still requires the Ethernet
source to be the MAC configured for that slot.

ICMP is not forwarded. IPv4 fragments are dropped. IPv6 (`0x86DD`) and
802.1Q (`0x8100`) are dropped. `AllowIPv6` and `AllowVLAN` skip that
ethertype drop and still do not forward the frame: v1 has no IPv6 stack
and does not parse a VLAN tag. There is no L2 bridge: a frame whose
destination MAC is not the gateway is dropped.

## Dial policy

`Policy` is the gate in front of every host socket. Hard denies are not
lifted by an allow CIDR:

- `127.0.0.0/8`, `0.0.0.0/8`, `::1`, `::`
- every address currently assigned to a host interface, on every port
  (this covers `:10250`, `:22`, and `:5900` when they are bound on the host)
- `100.64.0.1` except UDP/67, UDP/53, and TCP/53

Before the first snapshot, and whenever `--vm-network=nat`, these ranges
are denied unless an allow CIDR contains the address:

- `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`
- `169.254.0.0/16`, `fe80::/10`
- `224.0.0.0/4`, `255.255.255.255`, `ff00::/8`

Anything else, including public Internet addresses, is allowed. That is
the built-in policy. An allow entry of `0.0.0.0/0` lifts the private
ranges and does not lift the hard denies. There is no hostPort hairpin
between slots: a slot cannot dial the host, and it cannot dial the other
slot's stack.

After `ApplySnapshot`, the snapshot replaces that allow-CIDR decision.
`allow-public` permits destinations outside `denied_cidrs`, and a
service VIP key even when the ClusterIP is private. A direct dial to a
backend pod IP stays denied. `deny` permits only an explicit rule, and
an explicit rule wins over `denied_cidrs`. Hard denies still win,
including over `0.0.0.0/0` and over a listed backend. A VIP is translated
to the first listed backend that is not a hard deny. If every backend
is a hard deny, the dial is refused and the VIP itself is not dialed.
SCTP is not forwarded. IPv6 backends are skipped.

The policy, the cluster DNS table, and the flow sweep swap under one
lock. A tracked flow the new snapshot disallows has its host socket
closed. A flow that is still allowed stays up. New dials use the new
snapshot.

DNS for `*.svc.cluster.local` is answered from `ClusterTable` and is not
forwarded upstream. Before the first snapshot, and after a snapshot that
omits a name, the table is empty and the name is NXDOMAIN. A snapshot
replaces the whole table, so a previous pod's names do not linger.
Other names are resolved on the host. With a snapshot installed, an
upstream answer uses `AllowAnswer` (not a port-0 dial): `allow-public`
refuses addresses inside `denied_cidrs`, and `deny` refuses an address
no rule contains. Hard denies are applied first, so a name that resolves
to loopback or a host address is refused. The same `Policy.Allow` check
runs at dial time, so a guest that uses `8.8.8.8` instead of the gateway
resolver does not bypass it. IPv4-mapped IPv6 addresses are checked as
IPv4.

## Caps

Each slot defaults to 4096 conntrack entries, a 60s UDP idle timeout, and
a 30s TCP handshake timeout. The cap is taken before the handshake
finishes, so a SYN flood cannot open an unbounded number of host sockets
or stall the other slot. Established TCP has no idle timeout. A full
table resets the next TCP SYN.

## Flag

```
darwin-node --vm-supervisor=on --vm-network=userspace
```

`DARWIN_NODE_VM_NETWORK` sets the same mode. An explicit flag wins,
because `MergeEnv` runs before the flag is registered. Do not set that
variable in `io.darwin-node.node.plist` while `--vm-network` is already
an argument. `--vm-network` is not `--network-mode` and not
`DARWIN_NODE_NETWORK_MODE`.

`pkg/config.CheckStartup` rejects only one combination: `userspace` on
the agent role when `--vm-supervisor` is off. The supervisor process
accepts the flag on its own. The agent appends `--vm-network=userspace`
to the supervisor command when that mode is on, so launchd, which does
not inherit the agent environment, still sees it. On `nat` the spawn
command does not append `--vm-network`.

`deploy/launchd/io.darwin-node.node.plist` passes `--vm-network` `nat`.
To opt in, change that string to `userspace` and also set
`--vm-supervisor=on` plus a run directory. The historical slot plists
pass `nat` as well. Do not install them. A supervised agent removes
those jobs. `hack/dev-standalone.sh` passes `--vm-network=nat`.
`deploy/helm/darwin-node` does not run the agent and does not render
process arguments, so there is no Helm value for this flag. The steps
are in [vm-network-opt-in.md](vm-network-opt-in.md).

`--role=supervisor` without the flag keeps today's file-handle attachment
(256 KiB send buffer, 1 MiB receive buffer) and does not parse frames.

## Hardware-pending

Linux CI drives a fake guest over a socketpair and a SimVZ `StartVM`
with the gateway on. These checks need a Mac Mini and a real guest:

1. `VZFileHandleNetworkDeviceAttachment` on a socketpair whose buffers
   were requested at 4 MiB. `getsockopt(SO_SNDBUF)` on macOS should show
   the request was accepted. Linux CI clamps at `net.core.wmem_max` and
   only asserts that the buffer is larger than an unconfigured socket.
2. The guest receives DHCP `100.64.0.2` from `100.64.0.1` and completes
   TCP to a public address. The gateway computes TX checksums and accepts
   RX checksum offload.
3. The guest cannot dial the Mac's own interface addresses, including
   `:10250`, `:22`, and `:5900`.
4. Two slots cannot reach each other. `bridge100` is not used.
5. Leave the default at NAT until the checks on this list pass.
6. With a snapshot pushed, the guest resolves a `*.svc.cluster.local`
   name from that snapshot, a dial to the ClusterIP is translated to a
   listed backend, a dial to that backend's pod IP is refused, a
   NetworkPolicy deny mode refuses a public address that no rule
   allows, and loopback, the host's own addresses, and `100.64.0.1`
   except DHCP and DNS stay refused. An in-flight TCP flow that the
   new snapshot disallows is closed.

Linux CI does not attach `VZFileHandleNetworkDeviceAttachment`.
Hardware-gate stage 3 (`TestHW_MultiTenantNetworkIsolation`) scores
isolation JSON and does not score item 6. Both the real attachment and
that stage are still open on a Mac Mini. See
[hardware-gate.md](hardware-gate.md).
