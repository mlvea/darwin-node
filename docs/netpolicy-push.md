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
`netpolicy_hash`. The supervisor hello uses those same three fields to
report the generation it has already accepted. That report is not a
handshake field. `wire_minor` stays 0.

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

## Accepted generation on hello

When the handshake advertises `netpolicy`, the hello carries the
generation the gateway has already accepted.

| `netpolicy_result` | Meaning |
| --- | --- |
| `none` | No snapshot has been accepted since this VM started. `netpolicy_generation` is omitted because it is 0. |
| `floor` | `netpolicy_generation` and `netpolicy_hash` are the accepted snapshot. |

The report is omitted when `netpolicy` is not advertised. A supervisor
that advertises `netpolicy` and does not send `netpolicy_result` is not
reporting a floor. The agent still pushes. See "Generation after a
restart".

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

A cached snapshot is pushed after `StartVM`, before `Start` returns,
and before the guest workload is dialed. The VM does not keep running
workloads on a snapshot the supervisor has not accepted.

| Push error on `Start` | What happens |
| --- | --- |
| Missing `netpolicy` capability | Permanent. Reason `UserspaceNetPolicyUnsupported`. No VM is created. See the section above. |
| Supervisor rejection: invalid snapshot, validation error, generation or hash rejection, or the gateway refusing the apply | Permanent for that start. The VM is stopped, the slot is released, and the pod is `Failed` with reason `UserspaceNetPolicyRejected`. The event uses that reason. The start is not retried. |
| Transport: the control connection dropped, EOF, a timeout, or no control connection | Transient. The VM is stopped before the error returns, so nothing is left running without an accepted snapshot. The engine retries with the VM-boot backoff (1s, doubling, capped at 30s, attempt count unbounded) until the push is accepted, the error becomes permanent, or the pod context is cancelled. |

A push error on `Recover` that is not corrected stops that slot's VM
inside `Recover`. The machine is not returned, so the pod stays on the
node-restart settlement. `restartPolicy: Never` is `Failed` /
`NodeRestarted` and is not started again. `Always`, `OnFailure`, and an
empty policy receive one restart credit and boot again. A generation
that is behind the supervisor's floor is corrected before `Recover`
returns, and the VM stays up with the new snapshot. `Recover` does not
use the VM-boot backoff; a transport error there stops the slot.

A VM with no snapshot yet still starts. The gateway stays default-deny
until the first snapshot arrives. `Forbidden` on the policy list leaves
the compiler off, and default-deny is that policy.

Pushes happen on that start's adopt; on `Recover` and re-adopt, which
is the agent's reconnect to a supervisor that is still running; and
whenever the compiler emits a new hash. A supervisor process restart
resets the generation floor, so the next start's generation 1 applies
again.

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

The floor lives in the supervisor process. `StopVM` and a supervisor
process restart reset it to 0, so the next start's generation 1 applies.

The compiler's counter is in memory and starts at 1 after an agent
restart. The push does not require that counter to match the floor.
The cached snapshot keeps the compiler's generation. The bytes on
`ctrl.sock` may use a higher one. Generation is not part of the hash,
so that rewrite stays valid.

On `Recover` and re-adopt the new connection's hello reports the
accepted generation when the supervisor sends `netpolicy_result`. The
agent then pushes the cached snapshot as follows:

- The hello hash matches the snapshot. The push uses the floor
  generation. The reply is `same-hash`. The gateway is not applied
  again and no flow is torn down.
- The hello hash differs and the snapshot's generation is not already
  above the floor. The push uses one past the floor. The gateway swaps
  to that snapshot.
- The hello hash differs and the generation is already above the floor.
  The push is sent as the compiler numbered it.

A supervisor that omits `netpolicy_result` does not tell the agent the
floor. The agent sends the snapshot as numbered. A `stale` reply whose
hash is not the snapshot's hash, or a rejection whose text is
`generation reused with a different hash`, is corrected by a push above
the generation the supervisor just reported. That correction tries at
most four times. Any other rejection is permanent. On `Start` the VM is
stopped and the pod is `Failed` with reason `UserspaceNetPolicyRejected`.
On `Recover` the slot's VM is stopped and the machine is not returned.
If the four attempts are exhausted, the push fails the same way.

A later compiler generation that is still at or below the floor is
raised the same way on the next push.

## Tests

Linux CI covers the socketpair round trip, stale and same-hash
generations, oversize rejection, a missing capability on a new start
and on recover, gateway enforcement with the fake guest (VIP
translation, direct pod IP denied, deny mode, hard denies, service
DNS, teardown of a disallowed flow), re-push after adopt, and re-push
after a new supervisor process. It also covers a supervisor rejection
failing the pod once with reason `UserspaceNetPolicyRejected` and no
VM left running, a dropped `push_net_policy` connection retried after
the VM is stopped, an agent restart enforcing a changed snapshot above
the supervisor's floor (including a supervisor that omits the hello
floor), and a same-hash restart that does not apply the snapshot
again. SimVZ covers `StartVM` with the gateway on: an egress deny after
the adopt push opens no host socket, a later generation is pushed again
and allows the dial, and a supervisor that omits `netpolicy` does not
boot the VM. The engine test for that last case expects phase `Failed`,
reason `UserspaceNetPolicyUnsupported`, and no `BackOff` event.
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
