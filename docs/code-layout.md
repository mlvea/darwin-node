# Code layout

The packages below are split by concern so two changes can land without
editing the same file. Put a new concern in a new file in the same package.
Do not append it to `pkg/engine/engine.go`, `pkg/runtime/fake/fake.go`,
`pkg/config/config.go`, or `cmd/darwin-node/main.go`.

Those four files stay the entry points: engine state and `New`, the fake
runtime facade, configuration defaults, and process entry plus flag
registration. Exported names stay in the same package when a function moves.

## pkg/engine

| Concern | File |
| --- | --- |
| Pod record, constructor, slot and token hooks | `engine.go` |
| Create, cold start, warm adoption, MAC and agent token | `create.go` |
| Guest connect, fail, and succeed | `connect.go` |
| Close, drain, delete, teardown | `teardown.go` |
| Pod status and conditions | `pod_status.go` |
| Label and annotation updates | `update.go` |
| Exec, logs, SSH fallback | `exec.go` |
| Serial console socket | `console.go` |
| Image resolve and pull policy | `image.go` |
| Init containers | `init_container.go` |
| VM restart after a probe failure | `restart.go` |
| Debug snapshot and pod metrics | `debug.go` |

Host-port reservation and the proxy update already live in `probes.go`.
Disk recovery after a process restart lives in `recover.go`. Pods left on
disk across that restart live in `interrupted.go`. Extend those concerns in
a new file.

## pkg/runtime/fake

| Concern | File |
| --- | --- |
| Runtime facade, test hooks, `New` | `fake.go` |
| In-process machine | `machine.go` |

## pkg/config

| Concern | File |
| --- | --- |
| `Config`, defaults, listen address, graphics | `config.go` |
| Environment parsing (`MergeEnv`, `ApplyEnv`) | `env.go` |
| `Validate` | `validate.go` |
| `--vm-network` / `DARWIN_NODE_VM_NETWORK` | `vmnetwork.go` |

TLS and the kubelet client CA already have their own files (`tls.go`,
`clientca.go`).

## cmd/darwin-node

| Concern | File |
| --- | --- |
| `main` and flag registration | `main.go` |
| `--image-policy` | `image_policy.go` |
| Process wiring and the virtual-kubelet run | `run.go` |
| `console` command | `console_cmd.go` |
| `debug-dump` command | `debug_cmd.go` |
| `--vm-network` | `vmnetwork.go` |
| `--rollout-ring`, `--host-config-interval` | `rollout.go` |

Flags are registered in `buildCommand` in `main.go`. Add a new flag area as
a function in a new file and call it from `buildCommand`. Kubelet auth and
shutdown already have their own files. `--vm-network` is registered from
`vmnetwork.go`.

## pkg/supervisor

The slot control socket, lease, and adopt path stay in the existing
files under `pkg/supervisor`. The per-slot userspace egress gateway is
`pkg/supervisor/netgw` (gVisor netstack, DHCP, ARP, DNS, and the dial
policy). It runs only when `--vm-network=userspace`. The node agent
receives a dup of the NIC descriptor and must not read it while the
gateway runs. NAT stays the default. See
[egress-gateway.md](egress-gateway.md).

## pkg/netpolicy

`Compile` builds one versioned `NetPolicySnapshot` for one pod.
`cmd/darwin-node` starts `Compiler` only when `--vm-network=userspace`
and a list of pods, namespaces, services, nodes, endpointslices, and
network policies is allowed. `Forbidden` or `Unauthorized` emits
`NetPolicyRBAC` and leaves the gateways on the built-in default deny.
`Forward` pushes each snapshot the compiler emits. Pushes go out after
`StartVM`'s adopt, on `Recover` and re-adopt, and when the hash
changes. `pkg/supervisor/netgw.ApplySnapshot` installs `Policy` and
`Cluster` under one lock. NAT mode does not start the compiler. The
Warning `EgressOnlyNodeV1` is recorded from
`pkg/provider/egress_only.go`. The pod is still admitted. Chart
get/list/watch on pods, services, endpointslices, network policies,
and namespaces, plus list and watch on nodes, is granted only when
`rbac.identity=serviceaccount`.
See [network-policy-snapshot.md](network-policy-snapshot.md) and
[netpolicy-push.md](netpolicy-push.md).

## Hardware-gate network scorecard

Stage 3 `TestHW_MultiTenantNetworkIsolation` lives in `test/hwgate`.
It scores JSON. It does not boot a VM and it does not attach
`VZFileHandleNetworkDeviceAttachment`. The scorecard does not cover a
pushed `NetPolicySnapshot`. The skip rules and the
`./scripts/hw-gate.sh --stage 3` exit codes are in
[hardware-gate.md](hardware-gate.md). Nothing in that stage has run on
a Mac Mini. See [netpolicy-push.md](netpolicy-push.md).
