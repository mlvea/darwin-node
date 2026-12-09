# Pushing a network-policy snapshot

`--vm-network=userspace` makes each slot's supervisor enforce the pod's
`NetPolicySnapshot`. The node agent compiles that snapshot and pushes it
on the existing `ctrl.sock`. `--vm-network=nat` is the default and does
not compile, push, or check the capability.

Guest Ethernet stays inside the supervisor. The node agent never parses
it. The guest-agent protocol is not part of this path.

## Message

`push_net_policy` is one length-prefixed JSON frame, the same framing as
`start_vm`. The snapshot is the `net_policy` field, raw JSON, at most
256 KiB. A larger payload is rejected before decode. The frame limit
remains 1 MiB.

Decode is strict: `version`, `generation`, `hash`, `pod`,
`cluster_dns_records`, `service_vip_map`, `pod_egress_allow`, and
`denied_cidrs` are required; unknown fields are rejected; trailing
bytes are rejected; `version` must be 1; `generation` must be at least
1; `pod_egress_allow.mode` must be `allow-public` or `deny`; `hash`
must be the sha256 of the canonical body. The body does not include
`generation` or `hash`.

The reply carries `netpolicy_result`, `netpolicy_generation`, and
`netpolicy_hash`.

| Result | Meaning |
| --- | --- |
| `applied` | `generation` is higher than the floor. The gateway swapped to this snapshot. |
| `same-hash` | `generation` and `hash` both match the floor. Nothing is applied again and no flow is torn down. |
| `stale` | `generation` is lower than the floor. The reply is success and the gateway is left as it is. |

An equal generation with a different hash is rejected (`code` `netpolicy`).
The floor does not move. A push with no VM is `no_vm` and is not queued.
`StopVM` resets the floor to 0 so the next VM's generation 1 applies.

A higher generation is applied even when the hash matches the previous
body. Generation is not part of the hash, so that happens when the
compiler emits again after a no-op was skipped and then a later document
repeats a body the supervisor has not seen at that generation.

## Capability

The handshake capability is `netpolicy`. It is in the default
capability list beside `heartbeat` and `pause`. `wire_minor` stays 0:
this is not a new handshake field. A supervisor built before this
change does not advertise it. Unknown capability names stay off.

[vm-supervisor-versioning.md](vm-supervisor-versioning.md) lists
`netpolicy` beside `heartbeat` and `pause`. `wire_minor` stays 0.

## Fail-closed when the capability is missing

Userspace mode does not run a pod on the built-in default policy just
because the supervisor is old.

- A new pod: `Start` returns `ErrNetPolicyUnsupported` before `StartVM`.
  No VM is created. The error is permanent, so the engine does not
  leave the pod `Pending` with reason `BackOff` and does not retry the
  boot. The pod phase is `Failed`, the pod reason and the event reason
  are `UserspaceNetPolicyUnsupported`, and the slot is released on the
  existing start-error path. The node is not cordoned.
- A VM that is already running (adopt or recover) is not that failure.
  The VM stays up. The agent holds the slot the way a wire-major
  mismatch does. It does not call `StopVM`.
  The hold keeps a control connection so the dead-man stays disarmed,
  and it does not end early if a later dial advertises the capability.
  The slot stays occupied until that supervisor process exits. The hold
  text is `supervisor does not advertise netpolicy; userspace gateway
  left running with the default policy; slot N`. The pod placeholder
  reason and the event reason are `UserspaceNetPolicyUnsupported`. The
  node condition type stays `SupervisorVersionSkew`; its reason is
  `UserspaceNetPolicyUnsupported` when the hold text contains
  `does not advertise netpolicy`. A wire-major mismatch is decided
  first and keeps reason `WireMajorMismatch`.
- NAT mode does not check the capability. Recover of an older
  supervisor that omits `netpolicy` still adopts.

## When the compiler runs

The compiler starts only when `--vm-network=userspace` and a list of
pods, namespaces, services, nodes, endpointslices, and network policies
is allowed. `Forbidden` or `Unauthorized` logs once, emits
`NetPolicyRBAC`, and does not start the compiler. The process does not
exit. Gateways stay on the built-in default deny, which refuses
cluster and private ranges and does not answer `*.svc.cluster.local`.
Any other probe error is logged and the compiler still starts.

`Forward` pushes each emitted snapshot. A per-pod error on a VM that is
already running is reported through the failure callback and does not
stop the stream. That callback fails the pod.

A push during `Start`, when a snapshot is already cached, runs after
`StartVM`, inside adopt. `Start` then calls `StopVM` and returns the
error. A missing `netpolicy` capability is not this path: that error
is `ErrNetPolicyUnsupported` and is returned before `StartVM`. Any
other push error is not permanent. That includes `ErrNetPolicy` from a
rejected snapshot, a dropped control connection, and an apply failure.
The engine stops the machine, releases the slot, leaves the pod
`Pending` with reason `BackOff`, and retries the boot. It does not
fail the pod. A dropped control connection can be transient, so these
errors stay on that retry.

A push error on `Recover` is not the missing-capability hold.
`Recover` calls `StopVM`, removes the lease, and does not return the
machine. The pod stays on the node-restart settlement.
`restartPolicy: Never` is `Failed` / `NodeRestarted` and is not started
again. `Always`, `OnFailure`, and an empty policy receive one restart
credit and boot again. A VM with no snapshot yet still starts; the
gateway stays default-deny until the first snapshot arrives.

Pushes happen after `StartVM`, on that start's adopt; on `Recover`
and re-adopt, which is the agent's reconnect to a supervisor that is
still running; and whenever the compiler emits a new hash. A
supervisor process restart resets the generation floor, so the next
start's generation 1 applies again.

## What the gateway does with a snapshot

`ApplySnapshot` swaps the dial policy and the cluster DNS table under
one lock, then closes the host socket of any tracked flow the new
snapshot disallows. Flows that are still allowed stay up. New dials
use the new snapshot.

Hard denies always win: loopback, `0.0.0.0/8`, `::1`, every host
interface address, and `100.64.0.1` except DHCP and DNS. A snapshot
rule of `0.0.0.0/0` does not lift those. A backend that is a hard deny
is skipped. If none remain, the VIP dial is refused.

Before the first snapshot the cluster table is empty, so
`*.svc.cluster.local` is NXDOMAIN. Replacing a snapshot removes names
that are not in the new document.

## Generation after a restart

The floor lives in the supervisor process.

- Supervisor restart resets the floor to 0. The agent's re-push of
  generation 1 applies again.
- Agent restart, same supervisor process: the compiler starts its
  counter at 1. A re-push of generation 1 with the same hash is
  `same-hash` (the policy is already in place). A re-push of generation
  1 with a different hash is rejected (`code` `netpolicy`) and the
  floor does not move. A generation below the floor, which is what
  generation 1 is after the supervisor has already applied a later
  generation, is `stale` and is not applied. The compiler does not
  learn the supervisor's floor. A pod whose inputs change after that
  restart emits generation 2 or later, which applies.

## Tests

Linux CI covers the socketpair round trip, stale and same-hash
generations, oversize rejection, a missing capability on a new start
and on recover, gateway enforcement with the fake guest (VIP
translation, direct pod IP denied, deny mode, hard denies, service
DNS, teardown of a disallowed flow), re-push after adopt, and re-push
after a new supervisor process. SimVZ covers `StartVM` with the
gateway on: an egress deny after the adopt push opens no host socket,
a later generation is pushed again and allows the dial, and a
supervisor that omits `netpolicy` does not boot the VM. The engine
test for that last case expects phase `Failed`, reason
`UserspaceNetPolicyUnsupported`, and no `BackOff` event.
`FuzzNetPolicyMessage` fuzzes the decoder.

## Hardware-pending

The fake guest is not a macOS VM. On a Mac Mini, with
`--vm-network=userspace`, confirm the checks in
[egress-gateway.md](egress-gateway.md), including snapshot enforcement
on a real guest: DHCP `100.64.0.2`, public TCP, no dial to the host's
`:10250`, `:22`, or `:5900`, slots cannot reach each other, a ClusterIP
dial is translated, a direct pod IP is refused, hard denies win, and
`*.svc.cluster.local` comes from the snapshot. Leave the default at NAT
until those pass. Hardware-gate stage 3
(`TestHW_MultiTenantNetworkIsolation`) does not attach
`VZFileHandleNetworkDeviceAttachment` and does not score the snapshot
checks. See [hardware-gate.md](hardware-gate.md).
