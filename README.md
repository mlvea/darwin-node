# darwin-node

[![ci](https://github.com/mlvea/darwin-node/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/mlvea/darwin-node/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
![Status: alpha](https://img.shields.io/badge/status-alpha%20%C2%B7%20hardware%20pending-orange)

**Run macOS as Kubernetes pods on Apple Silicon.** `darwin-node` is a
[Virtual Kubelet](https://virtual-kubelet.io) node agent for M-series Macs.
It joins your cluster as a node. Each pod's first container is a macOS VM
booted with Apple's
[Virtualization.framework](https://developer.apple.com/documentation/virtualization)
(through [Code-Hex/vz](https://github.com/Code-Hex/vz)). Any other containers
run as Docker sidecars on the host. A Mac runs **at most two** of these VMs at
a time. The main use is macOS CI (Xcode builds, simulators, signing) scheduled
like any other workload.

---

> [!WARNING]
> **Alpha: control plane verified, hardware pending.**
> Most of this code was written with coding agents and is still under review.
> Linux and macOS CI cover the engine, guest protocol, images and kubelet auth,
> using a fake runtime. **No real VM has been booted under the release gate
> yet.** The staged hardware gate (`scripts/hw-gate.sh`) and the 24-hour
> Virtualization.framework soak have not been run on a real Mac. A green
> CI job is not that pass. Do not use
> darwin-node as the kubelet for a production Mac fleet. Flags, APIs and the
> guest protocol may still change. Provided **AS IS**, without warranty (see
> [License](#license)).

| Area | Status | How it's checked |
|---|---|---|
| Pod lifecycle, 2-slot admission, warm pool, cache volumes, drain | ✅ Verified (fake runtime) | `go test ./... -short -race` on Linux and macOS CI |
| Guest-agent protocol (framing, limits, capability handshake) | ✅ Verified | Unit and adversarial tests in `pkg/guest` |
| Kubelet authn/authz (client CA, TokenReview, SubjectAccessReview) | ✅ Verified against a real API server | `make test-kubelet-auth` (envtest, kube-apiserver + etcd 1.35) |
| Real VM boot, exec, logs, metrics, delete | ⏳ Hardware pending | `scripts/hw-gate.sh` on a Mac ([docs/hardware-gate.md](docs/hardware-gate.md)). A green CI job is not a hardware pass. `make test-hardware` is the older `darwin-hwtest` command |
| 24 h adopt/delete soak on Virtualization.framework | ⏳ Hardware pending | `make soak IMAGE=...`, not run yet |
| Per-VM supervisor (`--vm-supervisor`, default off) | ⏳ Linux tests cover the control socket, engine re-adopt, lease `host_boot_id` / `supervisor_proc_start`, and the grace-plus hang caps. The flag stays off until the Mac Mini fd, App Nap, and `kickstart -k` checks pass. `Connect` during `Start` is still hardware-pending | [docs/vm-supervisor.md](docs/vm-supervisor.md), [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md) |
| Per-pod VM identity | ⏳ Cold boot ignores image `machineIdData` and mints a `MacMachineIdentifier`; golden `aux.img` is cloned per pod. Linux tests in `pkg/vmidentity`. Distinct guest `IOPlatformUUID` values are hardware-pending | [docs/vm-identity.md](docs/vm-identity.md) |
| Guest Adopt | ⏳ Linux `pkg/vzcontract/uniqueness_test.go`. A guest agent that predates Adopt or `EphemeralKeychain` fails every pod until the image is rebuilt, unless `DARWIN_NODE_ALLOW_LEGACY_GUEST=1`. The Mac Mini checklist is open | [docs/guest-adopt.md](docs/guest-adopt.md), [docs/guest-keychain.md](docs/guest-keychain.md) |
| Guest ephemeral keychain | ⏳ Linux and SimVZ use an in-memory keychain. Each pod gets a fresh user keychain; the real `security` output is hardware-pending | [docs/guest-keychain.md](docs/guest-keychain.md) |
| Node certificates (opt-in, default off) | ⏳ Fake-clientset CSR suite. Mac Mini approval is still manual | [docs/node-certificates.md](docs/node-certificates.md) |
| Image signatures (`--image-policy`, default off) | ⏳ In-process registry and SimVZ: unsigned images fail `ImageSignatureInvalid` with no blob download, no VM, and no slot. A signed image booted on a Mac Mini has not been run | [docs/image-policy.md](docs/image-policy.md) |
| Userspace egress gateway (`--vm-network=userspace`) | ⏳ Linux socketpair tests, including a pushed `NetPolicySnapshot` applied on SimVZ `StartVM` and on a fake guest. A supervisor that omits `netpolicy` fails a new pod `Failed` / `UserspaceNetPolicyUnsupported` with no VM. Default remains `--vm-network=nat` (`VZNATNetworkDeviceAttachment`). The node plist passes `--vm-network` `nat`. A real `VZFileHandleNetworkDeviceAttachment` has not been run on a Mac Mini | [docs/egress-gateway.md](docs/egress-gateway.md), [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md) |
| Egress-only pod contract | ⏳ Warning `EgressOnlyNodeV1` when a Service selector or an ingress NetworkPolicy matches a pod on this node. The pod is still admitted. `--vm-network=userspace` pushes the snapshot and the gateway applies `Policy` and `Cluster` under one lock. A missing `netpolicy` capability fails a new pod once and holds a VM that is already running. NAT does not push. A real guest has not been run | [docs/netpolicy-push.md](docs/netpolicy-push.md) |
| Multi-tenant network isolation (hardware gate stage 3) | ⏳ Scorecard is in tree. It skips unless the host is Apple silicon, `DARWIN_NODE_USERSPACE_GATEWAY=1`, and `DARWIN_NODE_HW_GATE_NET_RESULT` is set. The scorecard does not cover snapshot enforcement. Nothing in this stage has run on a Mac Mini | [docs/hardware-gate.md](docs/hardware-gate.md) |
| Cluster-routable pod IP | ⏳ Design chosen, not built | See [Roadmap](#roadmap) |

---

## Contents

- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Scheduling a macOS pod](#scheduling-a-macos-pod)
- [Configuration](#configuration)
- [Build and test](#build-and-test)
- [CI](#ci)
- [Security model](#security-model)
- [Limitations](#limitations)
- [Hardware validation](#hardware-validation)
- [Roadmap](#roadmap)
- [Repository layout](#repository-layout)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [Lineage and credits](#lineage-and-credits)
- [License](#license)

## How it works

```mermaid
flowchart TD
    API[Kubernetes API server] -->|"node + pod watch<br/>exec/logs over TLS :10250"| DN

    subgraph Mac["Apple Silicon Mac (host)"]
        DN["darwin-node<br/>Virtual Kubelet provider"]
        DN --> ENG["engine<br/>2-slot table · warm pool · cache store"]
        ENG --> VZ["runtime/vz<br/>Virtualization.framework (Code-Hex/vz)"]
        ENG --> DK["Docker daemon<br/>host sidecars + init containers"]
        IMG[("image cache<br/>APFS clonefile overlays<br/>delta images")] --> VZ

        VZ --> VM1
        VZ --> VM2
        subgraph VM1["macOS VM — slot 1"]
            GA1["darwin-guest-agent (launchd)"]
        end
        subgraph VM2["macOS VM — slot 2"]
            GA2["darwin-guest-agent (launchd)"]
        end
        DN <-->|"vsock only<br/>length-prefixed JSON, protocol v1"| GA1
        DN <-->|vsock| GA2
    end

    VM1 -. "NAT (default) or bridged" .- NET((network))
    VM2 -. NAT .- NET
```

- **Pods.** `containers[0]` is the macOS VM. `containers[1..]` are Docker
  sidecars on the host. Init containers run on the host only.
- **Process boundary.** The VM is created in the agent process.
  `--vm-supervisor=on` (default `off`) moves it into the same binary
  started as `--role=supervisor --slot=N`, so an agent crash can leave
  that VM running. With the flag on, engine startup calls the adapter's
  `Recover` and reattaches a live supervisor as `Running` (no new VM).
  The flag stays off unless it is set, and it stays off until the Mac
  Mini file-descriptor, App Nap, and `kickstart -k` checks in
  [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md) pass.
  See [docs/vm-supervisor.md](docs/vm-supervisor.md) and
  [docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md).
- **Capacity.** Each VM takes one `darwin.node/vm-slot`. The node advertises
  that extended resource at the configured maximum (1 or 2) and fails closed
  there (Apple's macOS EULA and the XNU `hv_apple_isa_vm_quota` limit). If
  every slot is held and no warm VM can be reclaimed, the next pod is
  **rejected** with `VMCapacityExhausted`. It is not queued. The node does
  not publish `darwin.node/vm-full`; a stale taint is removed on the next
  status update. The node label stays `kubernetes.io/os=darwin`. Every
  node also publishes `darwin.node/os=macos:NoSchedule`, including with
  `--disable-taint`. A pod needs that toleration. See
  [docs/scheduling.md](docs/scheduling.md) and
  [docs/admission.md](docs/admission.md).
- **Guest agent.** `darwin-guest-agent` is baked into every image and runs
  under launchd. Exec (stdin, PTY, resize), logs, probes, metrics and shutdown
  all go to it over **vsock**. There is no TCP path to the agent. SSH is an
  opt-in last resort for images without an agent, and it only uses keys.
  After the agent dials and answers Ready, and before volumes are placed or
  the workload starts, the host sends `Adopt`, then installs a fresh user
  keychain, then starts the workload. A guest that cannot prove the reseed,
  or that cannot install the keychain, fails the pod. A later redial of a
  dropped session on that same boot does not send `Adopt` or install another
  keychain. A VM restart does both. An image whose agent predates
  `Adopt` or `EphemeralKeychain` fails every pod until the image is
  rebuilt, unless `DARWIN_NODE_ALLOW_LEGACY_GUEST=1`. See
  [docs/guest-adopt.md](docs/guest-adopt.md) and
  [docs/guest-keychain.md](docs/guest-keychain.md).
- **Images.** macOS disk images ship as OCI artifacts (Agoda-format artifacts
  can be read too). Each pod gets a copy-on-write overlay made with APFS
  `clonefile`. Cold boot leaves the image `machineIdData` unused and mints
  a new Mac machine identifier, plus a private clone of `aux.img`. Delta
  images patch a cached base in 4 MiB chunks and check the SHA-256 of the
  whole target disk. Keyed cosign checks are off until `--image-policy`
  is set. See [docs/vm-identity.md](docs/vm-identity.md) and
  [docs/image-policy.md](docs/image-policy.md).
- **Networking.** v1 pods are egress-only: no cluster-routable pod IP, and
  the pod is not a Service backend. `--network-mode=nat` (the default) uses
  `VZNATNetworkDeviceAttachment`. Bridged mode needs the
  `com.apple.vm.networking` entitlement.   `--vm-network` defaults to `nat`. It is not `--network-mode`.
  `userspace` (or `DARWIN_NODE_VM_NETWORK=userspace`) runs a per-slot gVisor
  egress gateway inside `darwin-node --role=supervisor`. `CheckStartup`
  rejects that mode on the agent role when `--vm-supervisor` is off, and
  that is the only rejected combination. The node plist passes
  `--vm-network` `nat`. Change that string to `userspace` and also set
  `--vm-supervisor=on` plus a run directory. Do not set
  `DARWIN_NODE_VM_NETWORK` beside that flag. That mode stays off until
  the Mac Mini checks in [docs/egress-gateway.md](docs/egress-gateway.md)
  pass. `hostPort` is a separate userspace TCP proxy. The pod IP comes
  from the guest agent. `userspace` pushes a per-pod `NetPolicySnapshot`
  on `ctrl.sock` after `StartVM`'s adopt, on recover and re-adopt, and
  when the compiled hash changes. The gateway applies `Policy` and
  `Cluster` under one lock. The compiler runs only in that mode, and
  only when a list of the snapshot inputs is allowed. A supervisor
  without capability `netpolicy` fails a new pod `Failed` /
  `UserspaceNetPolicyUnsupported` before `StartVM` and holds a VM that
  is already running. NAT does not push. See
  [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md) and
  [docs/netpolicy-push.md](docs/netpolicy-push.md).
- **GPU.** Paravirtual Metal (`VZMacGraphicsDevice`), shared between the VMs.
  There is no PCIe passthrough. `darwin.node/metal` is a scheduling token, not
  isolation.

More detail: [docs/architecture.md](docs/architecture.md) and the
[ADRs](docs/adr/0000-index.md).

## Requirements

| | |
|---|---|
| Host | Apple Silicon Mac (`uname -m` → `arm64`). Intel Macs are out of scope. |
| macOS (host) | **13** (Ventura) or newer. `Available()` in `pkg/runtime/vz` refuses an older host. |
| macOS (guest) | **13** or newer. The guest agent has no transport except vsock. |
| Go | **1.26.3** (`go 1.26.3` in [go.mod](go.mod)). CI uses `go-version-file: go.mod`. The userspace egress gateway imports gVisor, and this module builds with that Go version. |
| Signing | `codesign` with [resources/entitlements/darwin-node.entitlements](resources/entitlements/darwin-node.entitlements) (`com.apple.security.virtualization`, network client/server). An ad-hoc signature (`make sign`) is enough for NAT on the Mac that built the binary. Bridged mode needs `com.apple.vm.networking` ([release entitlements](resources/entitlements/darwin-node.release.entitlements)), which Apple must approve. |
| Sidecars | A Docker daemon on the host (Docker Desktop, Colima or similar). Only needed if pods have sidecars. |
| Cluster | Any Kubernetes cluster. darwin-node authenticates as `system:node:<nodename>` in group `system:nodes`. |
| Images | A baked macOS image directory (`disk.img`, `aux.img`, `config.json`) with the guest agent injected, or an OCI ref to one. |

**Why macOS 13 is the floor.** Checked against Code-Hex/vz v3.7.1, the
module this tree imports. `NewMacOSBootLoader`, the Mac platform
configuration, Mac graphics, and `Stop` need a macOS 12 host. NAT
(`NewNATNetworkDeviceAttachment`) and the virtio-socket device are
macOS 11. Two calls the boot path actually makes are macOS 13, and those
set the floor:

- `vz.MacOSGuestAutomountTag` is how every shared volume is attached
  (`attachShares`). An older host returns an error, so secrets,
  ConfigMaps, hostPath, and cache volumes fail to mount. Apple
  automounts that tag only in a **macOS 13 or later guest**.
- The guest agent dials the host with `AF_VSOCK` (`DialHostVsock`).
  macOS guests gained that socket family in macOS 13, and the agent
  has no second transport.

The host has to support the guest's hardware model, so a macOS 13 guest
needs a macOS 13 or newer host. `NewMacTrackpadConfiguration` is macOS 13
as well, and `attachInput` treats a failure as fatal.

Later framework APIs stay off this floor because the boot path does not
call them, and adopting one would be a new feature. The boot disk uses
`NewDiskImageStorageDeviceAttachment`. That attachment's default is full
synchronization, which keeps data across a host panic or power loss.
The explicit cache/sync initializer (macOS 12) has the same full mode;
its `None` mode is faster and gives up that durability, which cache-volume
snapshots rely on. VM save/restore (`SaveMachineStateToPath` /
`RestoreMachineStateFromURL`, macOS 14) is how the snapshot pool in the
[Roadmap](#roadmap) should work. The Mac keyboard is macOS 14. USB
controllers are macOS 15. `Available()` is the existing runtime gate, and
it now fails the host when `MacOSGuestAutomountTag` is unavailable. The
process does not inspect the guest's version.

## Quick start

### 1. Build and sign

```bash
make build   # bin/darwin-node, darwin-guest-agent, darwin-image, darwin-hwtest, darwin-soak
make sign    # ad-hoc codesign with the Virtualization entitlement
codesign -d --entitlements :- bin/darwin-node   # should list com.apple.security.virtualization
```

| Binary | Role |
|---|---|
| `bin/darwin-node` | Host node agent. Also has the `console` and `debug-dump` subcommands. |
| `bin/darwin-guest-agent` | In-guest daemon. `darwin-image inject-agent` bakes it into images. |
| `bin/darwin-image` | `restore` (IPSW), `inject-agent`, `pack`, `pull`, `verify`, `delta-create`, `delta-apply` |
| `bin/darwin-hwtest` | Hardware release gate |
| `bin/darwin-soak` | Adopt/delete soak harness |

### 2. Try it without a cluster (any OS, fake runtime)

```bash
./bin/darwin-node --runtime=fake --standalone --allow-nat-workloads --nodename=debug-mac
# prints capacity: pods=2, vm=2, ...
# or: hack/dev-standalone.sh   (builds, then runs the same with --log-level=debug)
```

### 3. Bake a macOS image (Apple Silicon only)

```bash
bin/darwin-image restore      --ipsw <path-to-ipsw> --out out/macos-15
bin/darwin-image inject-agent --image out/macos-15
bin/darwin-image pack         --image out/macos-15 --hardware-model <model-from-restore>
```

### 4. Join a cluster

Cluster mode **will not start** without a kubelet serving cert/key and a
client CA. The kubelet HTTP server listens on `127.0.0.1:10250` by default.
Set `--listen-address` to an address the API server can reach, or
`kubectl exec` and `kubectl logs` will not work.

```bash
export KUBECONFIG=$HOME/.kube/config            # identity: system:node:<nodename>
export APISERVER_CERT_LOCATION=$HOME/.kube/tls.crt
export APISERVER_KEY_LOCATION=$HOME/.kube/tls.key
export APISERVER_CA_CERT_LOCATION=$HOME/.kube/ca.crt

./bin/darwin-node \
  --nodename="$(hostname | tr '[:upper:]' '[:lower:]')" \
  --listen-address="$(ipconfig getifaddr en0)" \
  --allow-nat-workloads

kubectl get node -o jsonpath='{.items[*].status.capacity}'
# pods=2, darwin.node/vm=2, darwin.node/vm-slot=2, darwin.node/metal=2
```

To run it as a service, use the launchd plist at
[deploy/launchd/io.darwin-node.node.plist](deploy/launchd/io.darwin-node.node.plist)
(edit `CHANGE_ME`, the paths and the environment first). Copy
[deploy/launchd/darwin-node.conf](deploy/launchd/darwin-node.conf) to
`/etc/newsyslog.d/darwin-node.conf` so `/var/log/darwin-node/stdout.log`
and `stderr.log` rotate. See
[docs/installation.md](docs/installation.md) for launchd, log rotation,
shutdown, upgrades and Homebrew. The Homebrew formula is a sketch until
notarized release archives exist. Do not install the slot LaunchAgents
(`deploy/launchd/io.darwin-node.slot-0.plist` and `slot-1.plist`). They
are the historical persistent form. `--vm-supervisor-spawn=launchd`
writes a transient job under `/var/run/darwin-node` (`KeepAlive` false,
no `RunAtLoad`). The node-agent plist is unchanged. See
[docs/installation.md](docs/installation.md) and
[docs/host-reboot.md](docs/host-reboot.md).

### 5. Cluster-side RBAC (Helm, optional)

The agent runs on each Mac under launchd, **not** as a pod. The chart in
[deploy/helm/darwin-node](deploy/helm/darwin-node) only installs cluster-side
objects:

```bash
helm install darwin-node deploy/helm/darwin-node -n darwin-node --create-namespace
```

| Value | Default | Meaning |
|---|---|---|
| `rbac.identity` | `node` | `node`: use a `system:node:<nodename>` credential, so the Node authorizer and NodeRestriction apply (preferred). `serviceaccount`: bind a ServiceAccount and list every allowed namespace in `rbac.namespaces`. |
| `rbac.namespaces` | `[]` | Only used with `identity: serviceaccount` |
| `runtimeClass.enabled` | `false` | Installs RuntimeClass `darwin-vm`, which carries the node's static tolerations, including `darwin.node/os=macos:NoSchedule`, and `kubernetes.io/os=darwin` |
| `admission.slotRequest` | `false` | MutatingAdmissionPolicy (Kubernetes 1.32+) that sets `darwin.node/vm-slot: "1"` on container 0 |
| `admission.podProfilePolicy.enabled` | `false` | ValidatingAdmissionPolicy that mirrors the macOS VM pod profile. `failurePolicy` is `Fail`. The runtimeClassName match uses `runtimeClass.name`. See [docs/admission.md](docs/admission.md) |

The chart is version **0.3.1** (app version 0.3.0).

With `rbac.identity=serviceaccount` the ClusterRole grants `get`,
`list`, `watch`, `create`, `update`, and `patch` on `nodes`, and
`update` and `patch` on `nodes/status`. It also grants `get`, `list`,
and `watch` on pods, services, namespaces, endpointslices
(`discovery.k8s.io`), and network policies (`networking.k8s.io`). The
snapshot compiler uses those reads only when `--vm-network=userspace`.
The supervisor-skew cordon JSON-patches the node object, so `patch` on
`nodes` is the verb it uses. The agent does not call update. The rule
is cluster-wide, and NodeRestriction does not apply to this
ServiceAccount. The default `node` identity renders none of those
rules. On Kubernetes 1.32 and 1.35 the Node authorizer allows
`system:node:<nodename>` to patch and update its node object,
including `spec.unschedulable`. A role that can only patch
`nodes/status` denies that write. See
[docs/vm-supervisor-versioning.md](docs/vm-supervisor-versioning.md)
and [docs/security.md](docs/security.md).

## Scheduling a macOS pod

The node publishes these taints. A pod must tolerate the ones that are on.
`--disable-taint` drops the provider and `darwin.node/macos` taints.
`--allow-nat-workloads` drops the NAT taint. Neither drops
`darwin.node/os`. The node label stays `kubernetes.io/os=darwin`.

| Taint | When |
|---|---|
| `darwin.node/os=macos:NoSchedule` | Always, including with `--disable-taint` |
| `virtual-kubelet.io/provider=darwin-node:NoSchedule` | Unless `--disable-taint` |
| `darwin.node/macos=true:NoSchedule` | Unless `--disable-taint` |
| `darwin.node/nat-only=true:NoSchedule` | NAT mode without `--allow-nat-workloads` |

`darwin.node/vm-full` is not published. Capacity is the extended resource
`darwin.node/vm-slot` (capacity and allocatable equal the configured maximum).
A stale `vm-full` taint is stripped on the next status update. `darwin.node/vm`
and `darwin.node/metal` stay at the same count so older manifests still bind.
The scheduler accounts each extended resource on its own, so a pod should
request `darwin.node/vm-slot: "1"`.

Minimal pod (from [examples/pod.yaml](examples/pod.yaml)):

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: macos
spec:
  nodeSelector:
    kubernetes.io/os: darwin
  tolerations:
    - {key: darwin.node/os,             operator: Equal, value: macos,          effect: NoSchedule}
    - {key: darwin.node/macos,           operator: Equal, value: "true",        effect: NoSchedule}
    - {key: virtual-kubelet.io/provider, operator: Equal, value: darwin-node,   effect: NoSchedule}
    - {key: darwin.node/nat-only,        operator: Equal, value: "true",        effect: NoSchedule}
  containers:
    - name: macos
      image: registry.example.com/macos:15
      resources:
        requests:
          cpu: "4"
          memory: 8Gi
          darwin.node/vm-slot: "1"   # the scheduler contract
          darwin.node/vm: "1"        # kept so older manifests still bind
          darwin.node/metal: "1"
      readinessProbe:
        exec: {command: ["/usr/bin/true"]}
        initialDelaySeconds: 30
        periodSeconds: 10
```

More examples: [hybrid pod with sidecars](examples/pod-hybrid.yaml) and
[cache volumes](examples/pod-cache.yaml). With `runtimeClass.enabled` and
`admission.slotRequest` on, you only need `runtimeClassName: darwin-vm`.
See [docs/scheduling.md](docs/scheduling.md).

**Features beyond basic pods**

| Feature | How | Docs |
|---|---|---|
| Warm VM pool: pods adopt a pre-booted guest | `--warm-slots`, `--warm-image` | [docs/warm-pool.md](docs/warm-pool.md) |
| Cache volumes that outlive a successful pod (CoW restore; write-back is opt-in) | `cache.darwin.node/<name>: <guest-path>` plus `cache-write.darwin.node/<name>: "true"` and `--cache-writers` | [docs/cache-volumes.md](docs/cache-volumes.md) |
| Interactive exec, `logs -f` | `kubectl exec -it`, `kubectl logs -f`. `kubectl attach` returns an error and does not start a shell | [docs/architecture.md](docs/architecture.md) |
| Break-glass serial console | `--serial-console`, then `darwin-node console -n <ns> -p <pod>`. Separate from the per-VM `serial.log` | [docs/console.md](docs/console.md) |
| Host memory reservation | `--reserved-memory` default `12Gi`, `--slot-memory-cap` default `18Gi`. Capacity stays physical RAM; allocatable is capacity minus the reservation | [docs/memory-reservation.md](docs/memory-reservation.md) |
| Per-VM serial log | Every darwin/arm64 vz VM copies guest output to `<cache>/pods/<uid>/serial.log` (mode 0600, rotated at 16 MiB) | [docs/HARDWARE_VALIDATION.md](docs/HARDWARE_VALIDATION.md) |
| Pod disk clone | `disk.img` and `aux.img` are cloned one file at a time. On darwin, `clonefile` `ENOTSUP` returns an error that refuses a full copy | [docs/pod-disk-clone.md](docs/pod-disk-clone.md) |
| VZ transition trace (off unless set) | `--vz-trace-out` / `DARWIN_NODE_VZ_TRACE_OUT`, mode 0600. The agent token is redacted. The file leaves framework callback order unlabeled | [docs/vz-trace.md](docs/vz-trace.md) |
| Delta image updates | `darwin-image delta-create` / `delta-apply` | [docs/delta-images.md](docs/delta-images.md) |
| Debug snapshot without a cluster | `darwin-node debug-dump -o debug-snapshot.json` | [docs/testing.md](docs/testing.md) |
| Per-VM supervisor (default off) | `--vm-supervisor=on`, `--role=supervisor --slot=N` | [docs/vm-supervisor.md](docs/vm-supervisor.md) |
| Per-pod VM identity (always on, no flag) | Cold boot mints a Mac machine identifier and a private `aux.img` | [docs/vm-identity.md](docs/vm-identity.md) |
| Guest Adopt (always on) | Baked into the guest agent. `DARWIN_NODE_ALLOW_LEGACY_GUEST=1` skips only a guest that has no `Adopt` or `EphemeralKeychain` method | [docs/guest-adopt.md](docs/guest-adopt.md) |
| Per-job keychain (always on) | Fresh user keychain before Workload. Password stays in the guest. Golden login keychains are hidden. The System keychain is untouched | [docs/guest-keychain.md](docs/guest-keychain.md) |
| Node certificate bootstrap and rotation (default off) | `--rotate-server-certificates`, `--rotate-client-certificates`, `--bootstrap-kubeconfig`, `--cert-dir` | [docs/node-certificates.md](docs/node-certificates.md) |

Warm-pool adoption needs a matching image and a matching vCPU and memory
size. The pool boots 2 vCPU and 4 GiB, which is the default request, so a
pod that omits resources still matches. A mismatch cold-boots and leaves
the warm VM in the pool when another slot is free. A real pod cancels an
in-progress warm boot or evicts a warm guest before it is rejected. Adopting
a cached private image checks the pod's own pull credentials again, and every
adopted guest gets a new agent token. The slot is taken immediately before
`Create`/`Start`; image pull and boot backoff do not hold one.

## Configuration

Node flags below come from `buildCommand` in `cmd/darwin-node/main.go`,
and their defaults from `config.Default()` in `pkg/config/config.go`.
Supervisor flags are registered from that same command, and their
defaults come from `config.DefaultSupervisor()`. **Precedence is
defaults, then environment variables, then explicit flags.** An omitted
flag keeps the environment value. A flag on the command line replaces
it. `darwin-node --help` lists the flags, and the default it prints is
the value after the environment has been applied. A value `MergeEnv`
cannot parse is an error before that help text runs. A value that
parses and then fails `Validate` is an error when the command runs. The
flag is already applied by then, so it can stand in for an environment
value that would not validate.
[docs/installation.md](docs/installation.md) lists every variable
`Config.MergeEnv` and `(*Supervisor).MergeEnv` read, and the flags that
have no environment variable.

| Flag | Env | Default | Meaning |
|---|---|---|---|
| `--nodename` | `DARWIN_NODE_NAME` | lower-cased hostname | Kubernetes node name |
| `--provider-id` | – | empty | Provider ID reported to the API server |
| `--runtime` | `DARWIN_NODE_RUNTIME` | `vz` | `vz` (hardware) or `fake` (tests/CI) |
| `--standalone` | – | `false` | Run the engine without joining a cluster (dev) |
| `--max-vms` | `DARWIN_NODE_MAX_VMS` | `2` | Concurrent VMs, 1 or 2 |
| `--reserved-cpu` | `DARWIN_NODE_RESERVED_CPU` | `2` | Host CPUs withheld from Allocatable (`500m` is half a CPU) |
| `--reserved-memory` | `DARWIN_NODE_RESERVED_MEMORY` | `12Gi` | Host memory withheld from Allocatable. Previously `4Gi`. On a 48Gi host, allocatable memory is 36Gi. Capacity stays physical RAM (`hw.memsize`) |
| `--slot-memory-cap` | `DARWIN_NODE_SLOT_MEMORY_CAP` | `18Gi` | Maximum guest RAM for one VM. Must be positive. On darwin, startup refuses when reserved memory + 2×this cap exceeds `hw.memsize`. Equality is allowed. The 2 is the two VM slots, not `--max-vms` |
| `--vz-trace-out` | `DARWIN_NODE_VZ_TRACE_OUT` | empty (off) | Exclusive mode-0600 JSONL of Virtualization.framework transitions at the vz boundary. An empty variable turns the recorder off. A failed open fails `Create`. A later write error does not fail `Start` or `Stop` |
| `--reserved-ephemeral` | `DARWIN_NODE_RESERVED_EPHEMERAL` | `20Gi` | Host ephemeral-storage withheld from Allocatable |
| `--warm-slots` | `DARWIN_NODE_WARM_SLOTS` | `0` | Pre-booted idle VMs kept in free slots (0–2) |
| `--warm-image` | `DARWIN_NODE_WARM_IMAGE` | most recently used | Image pre-booted into warm slots |
| `--serial-console` | `DARWIN_NODE_SERIAL_CONSOLE` | `false` | Interactive serial port for `darwin-node console`. The per-VM `serial.log` is attached on every darwin/arm64 vz VM whether this flag is set or left off |
| `--shutdown-grace-period` | `DARWIN_NODE_SHUTDOWN_GRACE` | `60s` | Total budget for draining pods on SIGTERM/SIGINT |
| `--network-mode` | `DARWIN_NODE_NETWORK_MODE` | `nat` | `nat` or `bridged`. `disabled` passes validation and the VM still gets a NAT device unless the mode is `bridged` with an interface |
| `--vm-network` | `DARWIN_NODE_VM_NETWORK` | `nat` | `nat` keeps `VZNATNetworkDeviceAttachment` on the in-process runtime and does not compile or push a `NetPolicySnapshot`. `userspace` runs the per-slot egress gateway inside the supervisor and is the only mode that compiles and pushes the snapshot. This is not `--network-mode` / `DARWIN_NODE_NETWORK_MODE`. `(*VMNetwork).MergeEnv` reads the variable before `registerVMNetworkFlags`, so an explicit flag wins and an empty variable leaves `nat` from `config.DefaultVMNetwork()`. `CheckStartup` rejects only `userspace` on the agent role when `--vm-supervisor` is off. The supervisor role accepts `userspace` on its own. An unknown value fails validation. `deploy/launchd/io.darwin-node.node.plist` passes `--vm-network` `nat`. Change that string to `userspace` and also set `--vm-supervisor=on` plus a run directory. Do not set `DARWIN_NODE_VM_NETWORK` in that plist while the flag is present. Historical slot plists pass `nat` too; do not install them. There is no Helm value. See [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md), [docs/egress-gateway.md](docs/egress-gateway.md), and [docs/netpolicy-push.md](docs/netpolicy-push.md) |
| `--bridge-interface` | `DARWIN_NODE_BRIDGE_INTERFACE` (or `VZ_BRIDGE_INTERFACE` when the `DARWIN_NODE_` variable is empty) | empty | Host interface; required for bridged mode. Setting it while the mode is `nat` selects bridged |
| `--allow-nat-workloads` | `DARWIN_NODE_ALLOW_NAT_WORKLOADS` | `false` | Don't apply the `nat-only` taint |
| `--disable-taint` | – | `false` | Drop `virtual-kubelet.io/provider` and `darwin.node/macos`. `darwin.node/os=macos:NoSchedule` stays |
| `--cache-dir` | `DARWIN_NODE_CACHE_DIR` | `~/Library/Caches/io.darwin-node.node` | Image and overlay cache |
| `--cache-writers` | `DARWIN_NODE_CACHE_WRITERS` | empty (nobody) | Namespaces or `namespace/serviceaccount` allowed to write named caches back after exit 0. The flag wins when both are set |
| `--allowed-host-paths` | `DARWIN_NODE_ALLOWED_HOST_PATHS` | empty (deny all) | hostPath prefixes guests may use |
| `--log-level` | – | `info` | `debug`, `info`, `warn` or `error` |
| `--kubeconfig` | `KUBECONFIG` | `~/.kube/config` | Kubeconfig path. Loaded once when certificate rotation is off. A ServiceAccount kubeconfig remains that default |
| `--rotate-server-certificates` | `DARWIN_NODE_ROTATE_SERVER_CERTIFICATES` | `false` | Opt-in. Request kubelet serving certificates (signer `kubernetes.io/kubelet-serving`). darwin-node does not approve the CSR |
| `--rotate-client-certificates` | `DARWIN_NODE_ROTATE_CLIENT_CERTIFICATES` | `false` | Opt-in. Bootstrap and rotate the node client certificate as `system:node:<nodename>` in `system:nodes`. Requires `--bootstrap-kubeconfig` |
| `--bootstrap-kubeconfig` | `DARWIN_NODE_BOOTSTRAP_KUBECONFIG` | empty | Kubeconfig used to create the first node client CSR |
| `--cert-dir` | `DARWIN_NODE_CERT_DIR` | `~/Library/Application Support/io.darwin-node.node/pki` | Directory for rotated certificates. Created only when a rotation flag is on |
| `--listen-address` | `DARWIN_NODE_LISTEN_ADDRESS` | `127.0.0.1` | Kubelet HTTPS bind address (port `10250`, `KUBELET_PORT` to change). The flag wins when both are set |
| `--startup-timeout` | – | `0` (not set in `Default()`) | Passed to virtual-kubelet `Node.WaitReady`. A value of `0` adds no deadline: the call waits until the node is Ready, the controller exits, or the process context ends |
| `--init-timeout` | – | `2m` | Maximum wait for each init container |
| `--agent-ready-timeout` | `DARWIN_NODE_AGENT_READY_TIMEOUT` | `2m` | Budget for each guest-agent dial and ready check |
| `--insecure-registry` | `DARWIN_NODE_INSECURE_REGISTRIES` | empty | Registries allowed over plain HTTP (loopback is always allowed) |
| `--max-image-bytes` | `DARWIN_NODE_MAX_IMAGE_BYTES` | `256GiB` | Maximum declared or decompressed image size |
| `--max-image-compressed-bytes` | `DARWIN_NODE_MAX_IMAGE_COMPRESSED_BYTES` | `256GiB` | Maximum compressed blob size |
| `--image-disk-headroom` | `DARWIN_NODE_IMAGE_DISK_HEADROOM` | `10GiB` | Free space that must remain after an image write |
| `--image-pull-timeout` | `DARWIN_NODE_IMAGE_PULL_TIMEOUT` | `30m` | Deadline for one pull |
| `--image-read-stall` | `DARWIN_NODE_IMAGE_READ_STALL` | `2m` | Fail a pull when a registry read makes no progress for this long |
| `--image-policy` | `DARWIN_NODE_IMAGE_POLICY` | empty (off) | Path to a YAML or JSON image trust policy. Empty allows every admitted image. A bad file fails startup. See [docs/image-policy.md](docs/image-policy.md) |
| `--image-gc` | `DARWIN_NODE_IMAGE_GC` | `true` | Delete unused images and cache stores above the high threshold |
| `--image-gc-high-threshold` / `--image-gc-low-threshold` | `DARWIN_NODE_IMAGE_GC_{HIGH,LOW}_THRESHOLD` | `85` / `80` | Disk usage (%) at which GC starts and stops |
| `--image-gc-interval` | `DARWIN_NODE_IMAGE_GC_INTERVAL` | `5m` | How often GC runs |
| `--metrics-address` | `DARWIN_NODE_METRICS_ADDRESS` | `127.0.0.1:9102` | Prometheus `/metrics`. `off`, `disabled`, `-`, or empty disables it. An unset variable keeps the default |

`--reserved-memory` and `--slot-memory-cap` are registered by
`registerHardwareFlags`, which `buildCommand` calls after `MergeEnv`.
A host smaller than 48Gi must lower one or both, or `Validate` refuses
to start: the check is `reserved + 2 × slot cap` against `hw.memsize`.
Admission rejects a container-0 memory request above the slot cap with
`VMBudgetExceeded` before the allocatable check. An empty container-0
request is still 4Gi, and a request under 512Mi is raised to 512Mi.
Sidecar requests do not increase that guest RAM. Detail:
[docs/memory-reservation.md](docs/memory-reservation.md).

`image.CloneOverlay` creates the pod directory at mode 0700 and
`clonefile(2)`s `disk.img` and `aux.img` individually. A symlink or
directory source is refused. On darwin, `ENOTSUP` is returned with an
error that says a full copy was refused. Non-darwin still byte-copies
through `internal/clonefile.File`. A failure removes the directory this
call created. Detail: [docs/pod-disk-clone.md](docs/pod-disk-clone.md).

The vz trace recorder stays off until `--vz-trace-out` or
`DARWIN_NODE_VZ_TRACE_OUT` is set. It opens the JSONL file exclusively
at mode 0600, redacts the agent token, and appends `completion_handler`
after the `state_change` notifications this process drained. It leaves
`order` unset. Detail: [docs/vz-trace.md](docs/vz-trace.md).

Per-VM supervisor. Default `off` leaves today's in-process VMs in place.
With the flag on, engine startup calls the adapter's `Recover` and
reattaches a live supervisor. The control protocol, that reattach, and
the gaps that remain (with `--vm-network` left at `nat`, the file-handle
NIC is not bridged to host NAT; the supervised machine has no serial
console) are in
[docs/vm-supervisor.md](docs/vm-supervisor.md) and
[docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md). Launchd and
Virtualization.framework behaviour, including `Connect` during `Start`,
are hardware-pending. The socket path limit is in
[docs/installation.md](docs/installation.md).

Node certificates are opt-in and off by default. The four flags are
`--rotate-server-certificates`
(`DARWIN_NODE_ROTATE_SERVER_CERTIFICATES`),
`--rotate-client-certificates`
(`DARWIN_NODE_ROTATE_CLIENT_CERTIFICATES`),
`--bootstrap-kubeconfig` (`DARWIN_NODE_BOOTSTRAP_KUBECONFIG`), and
`--cert-dir` (`DARWIN_NODE_CERT_DIR`). With them off, the kubeconfig is
still loaded once and a new client certificate is still a new kubeconfig
and a restart. darwin-node does not approve CSRs. See
[docs/node-certificates.md](docs/node-certificates.md).

| Flag | Env | Default | Meaning |
|---|---|---|---|
| `--vm-supervisor` | `DARWIN_NODE_VM_SUPERVISOR` | `off` | `on` moves each VM into a slot supervisor |
| `--role` | `DARWIN_NODE_ROLE` | `agent` | `agent` (virtual kubelet) or `supervisor` (one slot, no image pull, no API watch, no `:10250`) |
| `--slot` | `DARWIN_NODE_SLOT` | `-1` | Slot `0` or `1`. `-1` means unset. Role `supervisor` requires `0` or `1` |
| `--vm-supervisor-run-dir` | `DARWIN_NODE_VM_SUPERVISOR_RUN_DIR` | `~/Library/Application Support/io.darwin-node.node/run` | Socket and boot-lease directory, mode `0700`. On macOS the socket path `<run dir>/slot-N.sock` must be at most 103 bytes |
| `--vm-supervisor-deadman` | `DARWIN_NODE_VM_SUPERVISOR_DEADMAN` | `5m` | After a disconnect while a VM is running, stop it once no agent has been connected for this long |
| `--vm-supervisor-spawn` | `DARWIN_NODE_VM_SUPERVISOR_SPAWN` | `subprocess` | `subprocess` starts the slot with `Setsid`. `launchd` runs `launchctl kickstart gui/<uid>/io.darwin-node.slot-N` |

Variables with no flag:

| Env | Meaning |
|---|---|
| `APISERVER_CERT_LOCATION`, `APISERVER_KEY_LOCATION` | Kubelet serving cert/key (**required** in cluster mode) |
| `APISERVER_CA_CERT_LOCATION` | Client CA for kubelet authn (**required** in cluster mode; re-read while running) |
| `DARWIN_NODE_GRAPHICS` | Guest display, e.g. `1920x1200@80`; `none` disables Metal |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Turns on OpenTelemetry trace export |
| `DARWIN_NODE_ENABLE_SSH_FALLBACK` | `true`/`1` turns on SSH for images with no agent (off by default) |
| `DARWIN_NODE_SSH_USER`, `DARWIN_NODE_SSH_PRIVATE_KEY_PATH`, `DARWIN_NODE_SSH_PRIVATE_KEY_BASE64`, `DARWIN_NODE_SSH_KNOWN_HOSTS`, `DARWIN_NODE_SSH_HOST_KEY` | SSH fallback settings (`VZ_SSH_*` aliases are also accepted). `DARWIN_NODE_SSH_PASSWORD` and `VZ_SSH_PASSWORD` are rejected at startup; password auth is not a fallback |
| `DARWIN_NODE_ALLOW_LEGACY_GUEST` | `1` or `true` lets a guest agent that has no `Adopt` or `EphemeralKeychain` method start. Default off: that image fails every pod until it is rebuilt. A bad proof, and a failed keychain step, still fail the pod. Read by the engine, not by `pkg/config` |
| `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM` | `1` or `true` makes `darwin-guest-agent` use the in-memory Adopt and keychain platforms. SimVZ sets it on the test child. A VM image's launchd job leaves it unset. Not a node flag |

> **Removed in PR #42:** `--agent-tcp-fallback`, `--listen` and
> `DARWIN_NODE_AGENT_TCP_FALLBACK`. The guest agent is reachable only over
> vsock, and setting the old variable does nothing.

## Build and test

Run all commands from the repo root. `make help` lists every target.

| Command | What it does | Needs a Mac? |
|---|---|---|
| `make build` | Builds all five binaries into `bin/` | No (vz code is only compiled on darwin/arm64) |
| `make sign` | Ad-hoc codesign `darwin-node`, `darwin-hwtest`, `darwin-soak` with entitlements | Yes |
| `make test-short` | `go test -short -count=1 -timeout 60s ./...`; never needs hardware | No |
| `make test` | `go test ./... -short -count=1 -race -timeout 600s`, the same command as the CI `test` jobs | No. On a Mac this still runs the Darwin `clonefile` path; nothing in the tree consults `testing.Short()` |
| `make test-kubelet-auth` | Live kube-apiserver + etcd (envtest 1.35) test of TokenReview and SubjectAccessReview; downloads binaries into `.cache/envtest` | No |
| `make lint` | `golangci-lint run` if installed (CI pins **v2.12.2**), otherwise `go vet` | No |
| `make vet` / `make fmt` / `make tidy` | `go vet`, `go fmt`, `go mod tidy` | No |
| `make soak` | 4-cycle fake-runtime adopt/delete soak | No |
| `make soak IMAGE=<dir>` | 24 h Virtualization.framework soak (`SOAK_CYCLES=N`, `SOAK_DURATION=30m` shorten it) | Yes |
| `make test-hardware IMAGE=<dir>` | Older `darwin-hwtest` checklist; prints `SKIP` if `IMAGE` is unset. The staged gate is `scripts/hw-gate.sh` | Yes |
| `make coverage` | Coverage profile + summary | No |
| `make licenses` | Regenerate `THIRD_PARTY_NOTICES` (run it after any dependency change) | No |
| `make dist` | `dist/` = binaries + LICENSE + NOTICE + THIRD_PARTY_NOTICES | No |
| `make check` | `fmt vet test build` | No |

`make test` runs the same command as the `test` and `test (linux)` jobs.
Those jobs run `go vet ./...` first. `pkg/engine` alone is about 90–165 s
under `-race`, which is why the timeout is 600s.

## CI

Workflow: [.github/workflows/ci.yml](.github/workflows/ci.yml) runs on every
push and pull request (`workflow_dispatch` runs it manually).

| Check | Runner | What it runs | Blocking |
|---|---|---|---|
| `test` | `macos-latest` | `go vet`, `go test ./... -short -race`, license-file checks, `make dist` | Yes |
| `test (linux)` | `ubuntu-latest` | `go vet`, `go test ./... -short -race` | Yes |
| `kubelet auth envtest` | `ubuntu-latest` | `make test-kubelet-auth` | Yes |
| `lint` | `ubuntu-latest` | golangci-lint **v2.12.2** with [.golangci.yml](.golangci.yml) | Yes |
| `govulncheck` | `ubuntu-latest` | govulncheck v1.7.0. Exit code 3 (findings reported) is printed and does not fail the job. The workflow message still describes that set as the Go 1.25 standard-library and dependency findings. The module requires Go 1.26.3 | No |
| `e2e (self-hosted)` | `[self-hosted, macOS, ARM64, darwin-node-e2e]` | Full `go test` including clonefile. **Only on `workflow_dispatch`, and no runner is attached yet, so it is skipped.** | – |

Hosted macOS runners run inside VMs and **cannot boot macOS guests** (Apple
offers no nested virtualization for macOS guests). So CI can't run the hardware
gate. That needs bare-metal Apple Silicon (see
[Hardware validation](#hardware-validation)). Hosted macOS jobs sometimes sit
in the queue. If one is cancelled with "not acquired by runner", re-run it.

## Security model

darwin-node is privileged: it creates VMs and serves exec and logs. Treat it
like a kubelet. Full threat model: [SECURITY.md](SECURITY.md) and
[docs/security.md](docs/security.md).

- **Kubelet API.** HTTPS only. Cluster mode won't start without a serving
  cert/key **and** a client CA (fail-closed, so `NoAuth` is never installed).
  Client certs are checked against that CA. Bearer tokens go through
  **TokenReview**, and every request is authorized with **SubjectAccessReview**
  (`nodes/log`, `nodes/proxy`, …). Anonymous requests get 401. The CA file is
  reloaded while running, and an invalid replacement keeps the previous bundle.
  The bind address is `127.0.0.1` by default.
- **Node identity.** Run as `system:node:<nodename>` in `system:nodes` so the
  Node authorizer and NodeRestriction limit the agent to its own node, its pods,
  and the Secrets and ConfigMaps those pods use. The Helm chart grants no
  cluster-wide Secret, ConfigMap or pod-delete rights.
- **Image signatures are opt-in.** An empty `--image-policy` still
  pulls any image admission allowed. With a policy file, `verify`
  rules require a keyed cosign signature over the resolved digest.
  See [docs/image-policy.md](docs/image-policy.md).
- **v1 pods are egress-only.** There is no cluster-routable pod IP, and the
  pod is not a Service backend. `--vm-network` defaults to `nat`.
  `userspace` parses guest Ethernet only inside the slot supervisor
  (gVisor). The node agent holds a dup of the NIC descriptor and must
  not read it while that gateway runs. ICMP is not forwarded, and IPv4
  fragments are dropped. `userspace` pushes a `NetPolicySnapshot` on
  `ctrl.sock`; the gateway applies `Policy` and `Cluster` under one
  lock. The compiler runs only in that mode. `Forbidden` or
  `Unauthorized` on the snapshot inputs emits `NetPolicyRBAC` and
  leaves the built-in default deny. A supervisor without capability
  `netpolicy` fails closed. NAT does not push. Chart get/list/watch on
  pods, services, EndpointSlices, NetworkPolicies, and namespaces, plus
  list/watch on nodes, is granted only when
  `rbac.identity=serviceaccount`. The default node identity does not
  get those rules. A real `VZFileHandleNetworkDeviceAttachment` and
  hardware-gate stage 3 have not run on a Mac Mini. See
  [docs/egress-gateway.md](docs/egress-gateway.md),
  [docs/netpolicy-push.md](docs/netpolicy-push.md), and
  [docs/security.md](docs/security.md).
- **Guest = hostile root.** The guest agent is reachable **only over vsock**.
  The plaintext TCP fallback, which sent the pod token in the clear, was removed
  in #42. Control frames are capped at 64 KiB (stream and materialize frames at
  16 MiB). An oversized frame, or JSON nested more than 32 deep, closes the
  session. Capabilities are negotiated in the handshake. Exit codes are clamped
  to 0..255, and guest text copied into PodStatus or events is cut to 1024
  printable characters. Guest CPU/memory numbers are untrusted telemetry for
  `kubectl top` and are never used for scheduling. `Adopt` does not make the
  guest trusted: the host checks the proof and rejects a sample this engine
  has already accepted. `Adopt` does not rotate the ECID.
  `DARWIN_NODE_ALLOW_LEGACY_GUEST` (default off) skips only a guest that has
  no `Adopt` or `EphemeralKeychain` method.
  `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM` is for the SimVZ child, not a
  VM image. Each pod otherwise gets a fresh user keychain;
  the password is drawn in the guest, golden login keychains are hidden,
  and the System keychain is untouched. See [docs/guest-adopt.md](docs/guest-adopt.md)
  and [docs/guest-keychain.md](docs/guest-keychain.md).
- **Volumes and images.** `hostPath` is denied unless `--allowed-host-paths` is
  set, and `/` is never shared. `CreatePod` admits `emptyDir`, `secret`,
  `configMap`, `downwardAPI`, allowlisted `hostPath`, and `projected`
  (`serviceAccountToken`, `secret`, `configMap`, `downwardAPI`).
  `volumeDevices` and any other volume source are `Failed` with reason
  `UnsupportedVolume` and a Warning event, before a slot is taken. See
  [docs/admission.md](docs/admission.md). Content volumes are bound read-only
  and symlinks are not followed on rewrite. Image digests are always verified.
  Image cache paths are separated by tenant, credentials are sent only to
  their own registry, and cache directories are `0700`.
- **Host sidecars.** Each pod's sidecars share one Docker bridge
  (`darwin-node-<uid>`, label `darwin-node=pod`) with `no-new-privileges`.
  `runAsUser`, `runAsGroup`, `readOnlyRootFilesystem`, and capability drops
  are applied. `allowPrivilegeEscalation: true`, `runAsNonRoot` without an
  explicit non-zero `runAsUser`, and `docker.sock` mounts are rejected on
  this path before a VM slot is taken. The image `USER` is not inspected.
  `CreatePod` rejects `privileged`, added capabilities, `hostNetwork`,
  `hostPID`, `hostIPC`, a `seccompProfile` other than unset or
  `RuntimeDefault`, `appArmorProfile`, `seLinuxOptions`, and
  `procMount: Unmasked` as `Failed` with reason `UnsupportedPodField` and
  a Warning event, before a slot is taken. Legacy seccomp and AppArmor
  annotations are not read. See [docs/admission.md](docs/admission.md).
  HTTP and TCP probes dial the container address from Docker inspect. An
  empty host, `localhost`, or a loopback address means that address, and
  any other host is refused without a dial. Loopback, unspecified,
  link-local, and multicast inspect results are refused. A named port is
  resolved from that container; an unknown name fails before the dial.
  hostPath binds are resolved and checked against the allowlist twice, and
  Docker receives the resolved path. Still open: the bridge is not
  `--internal` (the daemon gateway can reach the host network, and sidecars
  in one pod can reach each other), and `fsGroup` and `supplementalGroups`
  are not applied.
- **SSH fallback** is off by default, key-only, and never uses passwords.
- **Per-VM supervisor** is off by default. With `--vm-supervisor=on`, the
  run directory (mode `0700`) and a same-uid check on the Unix socket
  (`LOCAL_PEERCRED` on macOS, `SO_PEERCRED` on Linux) are the local trust
  boundary. The supervisor does not parse the guest protocol. The adapter
  calls `supervisor.Adopt` on first attach and on `Recover`. With the
  flag on, engine startup calls that `Recover` and reattaches a live
  supervisor. A lease without `host_boot_id` and `supervisor_proc_start`
  is rejected on re-adopt, and that pid is not signalled. That fence is
  unchanged: on the same boot it still rejects a PID another process
  reused. The started ledger `cache/pods/<uid>/started` (mode 0600, in
  the existing pod cache) records `kern.boottime` and `host_boot_id`.
  Writing it adds no privilege. The VM boot
  UUID and the socket handshake stay as they are. Kubelet TLS, the
  virtualization entitlement, and the guest handshake stay as they are
  with the flag off. The node plist sets `AbandonProcessGroup` and
  `ProcessType` `Interactive`. See
  [docs/vm-supervisor.md](docs/vm-supervisor.md),
  [docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md), and
  [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md).

**Reporting a vulnerability:** do **not** open a public issue. GitHub
private vulnerability reporting is the only channel: open the
[Security tab](https://github.com/mlvea/darwin-node/security) and choose
**Report a vulnerability**.

## Limitations

The full list is in [docs/limitations.md](docs/limitations.md). The ones that
matter most:

- **At most two macOS VMs per Mac.** This comes from Apple's licence and XNU and
  can't be changed. A pod that would exceed that, with nothing warm to reclaim,
  fails with `VMCapacityExhausted` and is not queued.
- **No Intel Macs, nested virtualization or GPU passthrough.** Metal is shared
  and paravirtual.
- **No PVC/CSI.** Cache volumes cover the main need (persistent DerivedData).
  In-place pod updates mean the pod is recreated.
- **v1 pods are egress-only.** There is no cluster-routable pod IP, and the pod is not a Service backend. A Service selector or an ingress NetworkPolicy that matches a pod on this node records Warning `EgressOnlyNodeV1`. The pod is still admitted. With `--vm-network=userspace` the agent pushes a `NetPolicySnapshot` on `ctrl.sock` after `StartVM`'s adopt, on recover and re-adopt, and when the hash changes. The gateway applies `Policy` and `Cluster` under one lock. The compiler starts only in that mode, and only when a list of the snapshot inputs is allowed. A supervisor without capability `netpolicy` fails a new pod `Failed` / `UserspaceNetPolicyUnsupported` before `StartVM` (no VM, slot released, node not cordoned, not left `Pending` / `BackOff`). A VM already running is held without `StopVM` and the node is cordoned `SupervisorVersionSkew` / `UserspaceNetPolicyUnsupported`. A snapshot push that fails for any other reason, after `StartVM`, stops the VM and the engine retries the boot. NAT does not push. `--vm-network=userspace` runs a per-slot gVisor gateway inside the supervisor (DHCP `100.64.0.2`, gateway and DNS `100.64.0.1`). ICMP is not forwarded and IPv4 fragments are dropped. `--vm-network=nat` (`VZNATNetworkDeviceAttachment`) stays the default. The node agent receives a dup of the NIC descriptor and must not read it while the gateway runs. The node plist passes `--vm-network` `nat`. Do not set `DARWIN_NODE_VM_NETWORK` beside that flag. Historical slot plists pass `nat`; do not install them. There is no Helm value. See [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md). Chart get/list/watch for pods, services, namespaces, EndpointSlices, and NetworkPolicies, plus list/watch on nodes, is granted only when `rbac.identity=serviceaccount`. The default node identity does not get those rules. The userspace path and hardware-gate stage 3 have not run on a Mac Mini. See [docs/egress-gateway.md](docs/egress-gateway.md), [docs/network-policy-snapshot.md](docs/network-policy-snapshot.md), and [docs/hardware-gate.md](docs/hardware-gate.md).
- **NAT is the default attachment.** Bridged mode needs an Apple-approved entitlement.
  Cluster-routable pod networking is designed but not built (see Roadmap).
- **Sidecars need Docker on the host.** HTTP and TCP probes dial the
  container's bridge address. Docker Desktop and Colima often do not route
  that subnet to the Mac, and the probe then fails closed with
  `probe dial failed`.
- **Liveness restarts.** After `failureThreshold` failures the VM waits 10s,
  then 20s, doubling to 5m, and that wait resets to 10s after 10 minutes
  without a restart. The phase stays `Running` and the slot stays held.
  There is no lifetime cap.
- **`kubectl attach` is an error.** The message is
  `attach is not supported; use kubectl exec or kubectl logs -f`, for the
  VM container and for a sidecar. Attach does not start a shell.
- **hostPort closes with the pod.** Deleting or failing the pod closes
  the listeners and every live splice. One side ending half-closes the
  other; both close after 5s. A dial to the guest gives up after 5s.
  The caps are 256 connections per pod and 512 per node. There is no flag.
- **Per-VM supervisor is off by default.** With `--vm-supervisor=on`, a supervisor that is still alive is reattached as `Running` after an agent restart: the slot stays held, the disk and agent token stay, the guest is redialed, and no new VM is booted. Init is not applied again. The workload is sent once when an equal-major handshake says it has not started. A wire-major mismatch, a supervisor with no wire major, or a protocol-major rejection does not stop the VM: the slot stays held and the node is cordoned `SupervisorVersionSkew` / `WireMajorMismatch` until the last held supervisor exits. With `--vm-network=userspace`, a running supervisor that omits capability `netpolicy` is the same hold, with reason `UserspaceNetPolicyUnsupported`. A new pod in that mode is `Failed` with reason `UserspaceNetPolicyUnsupported` before `StartVM` (no VM, not `Pending` / `BackOff`) and does not cordon the node. NAT mode does not check the capability. The node is made schedulable again only while `darwin-node.io/cordoned-by=supervisor-skew` is still set. An operator cordon is left in place, and an operator who clears `spec.unschedulable` during the hold is not cordoned again. The cordon is a JSON patch of the Node object. Chart 0.3.1 grants the ServiceAccount `patch` and `update` on `nodes` for that write. A `system:node` user is allowed it by the Kubernetes 1.32 and 1.35 Node authorizer; a `nodes/status`-only role is not, and a denied patch leaves a new cordon unset and an existing one in place. `--rotate-client-certificates` does not attach the node client (`SetSkewNodeClient` is not called), so that hold does not clear an operator cordon or a previous skew cordon. A dead supervisor on this boot keeps the node-restart settlement. A recorded host reboot settles `restartPolicy: Never` as `HostRebooted` without dialing the supervisor or waiting on the five-minute dead-man, and the slot is not acquired. `Always` and `OnFailure` keep the one-restart credit and boot again. A ledger with no boot identity stays on `NodeRestarted`. See [docs/host-reboot.md](docs/host-reboot.md). A supervisor that disappears while the pod is running is reason and message `supervisor lost`, and restart policy does not boot a replacement. With `--vm-network` left at `nat`, a guest booted with the flag on has no host network: the datagram NIC descriptor is handed to the agent and is not bridged. `--vm-network=userspace` runs the gateway inside the supervisor. The agent still receives that dup and must not read it. The node plist passes `--vm-network` `nat`. See [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md) and [docs/egress-gateway.md](docs/egress-gateway.md). The flag stays off until the Mac Mini fd, App Nap, and `kickstart -k` checks pass. Real launchd and Virtualization.framework behaviour, including `Connect` during `Start`, is hardware-pending. See [docs/vm-supervisor.md](docs/vm-supervisor.md), [docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md), [docs/vm-supervisor-versioning.md](docs/vm-supervisor-versioning.md), and [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md).
- **Cold boots do not share a machine identifier.** Image `machineIdData` is a template. Each cold boot mints a `MacMachineIdentifier` and a private `aux.img`. A missing, empty, or symlink golden aux fails the boot. There is no flag. Virtualization.framework has no vmgenid. See [docs/vm-identity.md](docs/vm-identity.md).
- **Guest Adopt and a per-job keychain are required.** An image whose guest agent predates `Adopt` or `EphemeralKeychain` fails every pod until it is rebuilt, unless `DARWIN_NODE_ALLOW_LEGACY_GUEST=1`. That variable skips only a missing method. The engine remembers 1024 accepted samples and then drops the oldest. Each pod gets a fresh user keychain with a guest-drawn password; golden login keychains are hidden and the System keychain is left in place. A dropped-session redial does not install another keychain. A VM restart does. The Mac Mini checklists are still open, including the real `security` output. See [docs/guest-adopt.md](docs/guest-adopt.md) and [docs/guest-keychain.md](docs/guest-keychain.md).
- **Node certificate rotation is off by default.** `--rotate-client-certificates` makes the process `system:node:<nodename>` in `system:nodes`. The ServiceAccount kubeconfig remains the default. darwin-node does not approve CSRs, and join waits until the client certificate is signed. That client is not attached to a supervisor-skew hold (`SetSkewNodeClient` is not called). See [docs/node-certificates.md](docs/node-certificates.md).
- **macOS pods only.** The node always publishes `darwin.node/os=macos:NoSchedule`. Container 0 has to use a conventional disk-image repository name, or the pod sets `darwin.node/disk-image: "true"`. Init and sidecar CPU and memory requests count against that one VM, and those processes still start on the host. The VM still boots at container 0's size (default 2 vCPU / 4 GiB). See [docs/admission.md](docs/admission.md).
- **Image signatures are off by default.** `--image-policy` (`DARWIN_NODE_IMAGE_POLICY`) requires a keyed cosign signature for `verify` rules before layers are downloaded and before a pod takes a slot. No policy file keeps today's pull behaviour. `ImageSignatureInvalid` and `ImagePolicyDenied` are terminal. A signed boot on real Mac hardware has not been run. Diagnosis: [docs/image-policy.md](docs/image-policy.md#troubleshooting).
- **No real hardware run yet.** See the status table at the top.

## Hardware validation

[docs/HARDWARE_VALIDATION.md](docs/HARDWARE_VALIDATION.md) points at the
staged Mac Mini gate, `scripts/hw-gate.sh`
([docs/hardware-gate.md](docs/hardware-gate.md)). It is pull-based. There
is no GitHub self-hosted runner for it. Exit 0 is a pass of the requested
stages, exit 1 is the first failed stage, and exit 2 stops at a
hardware-pending stage. `./scripts/hw-gate.sh --stage 3` runs
`TestHW_MultiTenantNetworkIsolation` first. A failure there is exit 1.
The test skips unless the host is Apple silicon,
`DARWIN_NODE_USERSPACE_GATEWAY` is `1` or `true`, and
`DARWIN_NODE_HW_GATE_NET_RESULT` points at the assembled JSON.
`DARWIN_NODE_HW_GATE_EXECUTE=1` without that result refuses to pass.
With the gateway variable unset the test skips even when execute is
set, so a NAT or `bridge100` run is not scored as isolation. The older
stage 3 skeletons still skip, so `--stage 3` exits 2 until they are
real. Nothing in this stage has run on a Mac Mini. The scorecard
(ARP spoof, dials to loopback and the host on `:10250`, `:22`, and
`:5900`, IMDS, the other slot, 256-MAC DHCP exhaustion, DNS rebinding,
public HTTPS, and more than 300 sequential boots) is described in
[docs/hardware-gate.md](docs/hardware-gate.md). It does not cover a
pushed `NetPolicySnapshot` (cluster DNS from the snapshot, ClusterIP
translation, a direct pod IP refused, NetworkPolicy deny, or an
in-flight flow closed). A real
`VZFileHandleNetworkDeviceAttachment` is the same open Mac Mini check.
See [docs/netpolicy-push.md](docs/netpolicy-push.md). Stage 0 checks codesign entitlements on
`bin/darwin-node` and `bin/darwin-vm-supervisor`
(`DARWIN_NODE_SUPERVISOR_BIN`). A green CI job is not a hardware pass.
The shipped SimVZ latency file
`pkg/runtime/simvz/testdata/latency_example.jsonl` is placeholder data,
not a measurement. `make test-hardware` is the older `darwin-hwtest`
checklist in that same doc.

**Status (29 Nov 2026): not yet run.** Results go in the result sheet in that
doc and in the PR that records them. The per-VM supervisor's LaunchAgents,
`launchctl kickstart`, and Virtualization.framework paths (file-handle NIC,
vsock `Connect`, pause/save) are a separate hardware-pending list. CI checks
the slot plist text. It does not boot launchd or a VM. Also still open on
a Mac Mini: stage 3 multi-tenant network isolation, the supervisor fd-flatness, App Nap, and `kickstart -k` checks
in [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md), the
two-guest `IOPlatformUUID` checks in
[docs/vm-identity.md](docs/vm-identity.md), and the Adopt checklist in
[docs/guest-adopt.md](docs/guest-adopt.md).

## Roadmap

In rough order. See [docs/stability.md](docs/stability.md) for the full path
to beta.

1. **Hardware gate + 24 h soak** on a bare-metal Mac Mini, run as a pull-based
   gate. This blocks any "beta" label.
2. **Finish the hardening pass.** Sidecar isolation is on main: a per-pod
   bridge, `no-new-privileges`, and container-address probes. The pod
   profile rejects privileged containers, added capabilities, host
   namespaces, non-default seccomp, AppArmor, and SELinux before a slot
   is taken. See [docs/admission.md](docs/admission.md). Still open on
   the sidecar path: an `--internal` bridge, plus `fsGroup` and
   `supplementalGroups`. hostPort connection lifecycle is in place:
   splices half-close, and pod delete or failure closes the listeners
   and the live connections. `darwin.node/vm-slot` scheduling,
   warm-pool image and size matching, and liveness backoff are in place.
3. **Cluster-routable pod IPs.** v1 is egress-only.
   `--vm-network=userspace` is the per-slot gVisor gateway, and NAT stays
   the default until the Mac Mini checks pass. A cluster-routable
   address, compatible with the cluster CNI, is still the open design.
   See [docs/egress-gateway.md](docs/egress-gateway.md).
4. **Images and supply chain:** compressed (zstd) OCI layers and a
   separate read-only toolchain disk. Keyed, offline cosign verification
   is in and opt-in (`--image-policy`); keyless signing, Fulcio, and
   Rekor are not. A signed image has not been booted on a Mac Mini.
   See [docs/image-policy.md](docs/image-policy.md).
5. **Faster starts:** a VM save/restore snapshot pool
   (`SaveMachineStateToPath` / `RestoreMachineStateFromURL`, macOS 14) in
   place of the live warm pool. Needs hardware.
6. **Sidecars:** Apple's Containerization framework in place of the host
   Docker daemon.
7. Later: PVC/local CSI on APFS clonefile, and `VirtualMachine` CRDs.

## Repository layout

```
cmd/darwin-node      host agent (+ console, debug-dump subcommands)
cmd/guest-agent      in-guest agent (darwin-guest-agent)
cmd/darwin-image     restore / inject-agent / pack / pull / verify / delta
cmd/darwin-hwtest    older hardware checklist (`make test-hardware`)
cmd/darwin-soak      adopt/delete soak harness
pkg/provider         Virtual Kubelet adapter
pkg/engine           pod lifecycle, warm pool, caches, probes, console bridge
pkg/runtime          vz (darwin/arm64), fake, simvz (Linux stand-in), supervised adapter
pkg/supervisor       per-VM control socket, boot lease, and pkg/supervisor/netgw (userspace egress gateway)
pkg/netpolicy        NetPolicySnapshot compile and, with --vm-network=userspace, push on ctrl.sock
pkg/guest            agent protocol, transports, PTY exec
pkg/image            OCI pull, overlays, deltas, provenance
pkg/capacity         2-VM slot table
pkg/sidecar          host Docker sidecars
pkg/config           flags, env, defaults, TLS / client CA
deploy/              launchd plists, Helm chart, Homebrew formula (sketch)
docs/                user docs + docs/adr/ decision records
examples/            pod manifests
```

Which file a new concern belongs in is [docs/code-layout.md](docs/code-layout.md).
`engine.go`, `fake.go`, `config.go`, and `main.go` stay the entry points.

## Documentation

| Doc | What it covers |
|---|---|
| [docs/installation.md](docs/installation.md) | Build, sign, launchd, upgrades, Helm |
| [docs/architecture.md](docs/architecture.md) | How the pieces fit together |
| [docs/vm-supervisor.md](docs/vm-supervisor.md) | Per-VM supervisor (`--vm-supervisor`, default off), control socket, launchd slots |
| [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md) | Fd, death watch, stop budgets, and the Mac Mini checks that keep `--vm-supervisor` default off |
| [docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md) | Engine re-adopt of a live supervisor when `--vm-supervisor` is on |
| [docs/host-reboot.md](docs/host-reboot.md) | Host reboot versus a same-boot restart (`HostRebooted`, transient launchd jobs) |
| [docs/hardware-gate.md](docs/hardware-gate.md) | Pull-based Mac Mini gate (`scripts/hw-gate.sh`), including stage 3 network isolation |
| [docs/egress-gateway.md](docs/egress-gateway.md) | Per-slot userspace egress gateway (`--vm-network=userspace`). NAT stays the default |
| [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md) | How to change the launchd `--vm-network` `nat` argument to `userspace` |
| [docs/netpolicy-push.md](docs/netpolicy-push.md) | `push_net_policy` on `ctrl.sock`: capability `netpolicy`, when a snapshot is pushed, and the generation floor |
| [docs/network-policy-snapshot.md](docs/network-policy-snapshot.md) | Egress-only contract, `NetPolicySnapshot`, and the serviceaccount RBAC |
| [docs/vzcontract.md](docs/vzcontract.md) | VZ contract, phase deadlines, and the `hw/` trace schema |
| [docs/vm-supervisor-versioning.md](docs/vm-supervisor-versioning.md) | Wire-major handshake. A mismatch holds the VM and cordons the node |
| [docs/vm-identity.md](docs/vm-identity.md) | Per-pod Mac machine identifier and private NVRAM on cold boot |
| [docs/guest-adopt.md](docs/guest-adopt.md) | Guest `Adopt` reseed barrier |
| [docs/guest-keychain.md](docs/guest-keychain.md) | Per-job user keychain installed before Workload |
| [docs/node-certificates.md](docs/node-certificates.md) | Opt-in node client and kubelet serving certificate rotation |
| [docs/kubeconfig-rotation.md](docs/kubeconfig-rotation.md) | Default one-shot kubeconfig load and serving-file reload |
| [docs/simvz.md](docs/simvz.md) | Linux stand-in for the VM runtime. It is not selected by `--runtime` |
| [docs/code-layout.md](docs/code-layout.md) | Where a new file goes, so `engine.go`, `fake.go`, `config.go`, and `main.go` stay the entry points |
| [docs/scheduling.md](docs/scheduling.md) | `darwin.node/vm-slot`, taints, RuntimeClass, LimitRange |
| [docs/admission.md](docs/admission.md) | macOS-only taint, disk-image name check, one-VM CPU and memory budget, pod profile |
| [docs/warm-pool.md](docs/warm-pool.md) | Warm VM lifecycle and adoption rules |
| [docs/cache-volumes.md](docs/cache-volumes.md) | Cache annotations and snapshot store |
| [docs/delta-images.md](docs/delta-images.md) | Delta format and apply algorithm |
| [docs/image-policy.md](docs/image-policy.md) | Keyed cosign signatures (`--image-policy`), policy file, and how to diagnose `ImageSignatureInvalid` and `ImagePolicyDenied` |
| [docs/console.md](docs/console.md) | Serial console |
| [docs/gpu.md](docs/gpu.md) | Shared Metal |
| [docs/security.md](docs/security.md) | Threat model, fail-closed defaults |
| [docs/host-config-fingerprint.md](docs/host-config-fingerprint.md) | Canonical host-config hash, drift condition, canary gate |
| [docs/limitations.md](docs/limitations.md) | What this is not |
| [docs/testing.md](docs/testing.md) | Unit, fake runtime, hardware e2e |
| [docs/kubelet-conformance.md](docs/kubelet-conformance.md) | SimVZ kubelet pod-lifecycle cases (`pkg/kubeletconformance`) |
| [docs/stability.md](docs/stability.md) | What is proven, and the path to beta |
| [docs/HARDWARE_VALIDATION.md](docs/HARDWARE_VALIDATION.md) | Points at `scripts/hw-gate.sh`. The older `make test-hardware` checklist is still described there |
| [docs/adr/](docs/adr/0000-index.md) | Architecture decision records |
| [docs/credits.md](docs/credits.md) | Lineage and third-party licences |

## Contributing

Issues and focused PRs are welcome. Details are in
[CONTRIBUTING.md](CONTRIBUTING.md). The ground rules:

- **Everything goes through a pull request against `main`.** No direct pushes
  to `main`, and no force-pushes to shared branches. When `main` moves, update
  your branch with a merge commit.
- **CI must be green on the PR's head commit**: `test` (macOS), `test (linux)`,
  `kubelet auth envtest` and `lint`. A maintainer merges after review.
- **Review it like an audit.** Much of the code is agent-written. Be especially
  careful with `pkg/engine`, `pkg/guest`, `pkg/runtime/vz`, TLS and images.
- **Write tests first** against shipped functions. Use the fake runtime
  (`--runtime=fake`) for lifecycle work. Hardware boots are not required for
  unit PRs. If something can only be proven on a Mac, put it under a
  **Hardware-pending** heading in the PR description.
- **PR descriptions:** Summary, the item IDs addressed, Hardware-pending, and
  Test evidence (the exact commands and their results).
- **Keep the docs in sync.** If you change a default, update `README.md`,
  `docs/` and `docs/limitations.md` (and add an ADR for an architectural
  change).
- **Dependencies:** run `make licenses` and commit `THIRD_PARTY_NOTICES`.
  Don't commit `bin/`, `dist/`, `*.img`, `*.ipsw`, certificates or
  `debug-snapshot.json`.

## Lineage and credits

darwin-node builds on the idea of Agoda's
[macOS-vz-kubelet](https://github.com/agoda-com/macOS-vz-kubelet) (Apache-2.0,
2024): Virtualization.framework VMs as Virtual Kubelet pods, with host sidecars,
`clonefile` disks and OCI images. It is a separate Go module because three core
defaults are reversed:

1. The guest is a peer reached over vsock, not an SSH target.
2. Capacity is enforced (a pod is rejected), not queued.
3. Operations are safe by default: TLS is required, digests are always
   verified, and crash recovery always runs.

Agoda-format OCI artifacts can still be read. The full attribution is in
[NOTICE](NOTICE) and [docs/credits.md](docs/credits.md). Thank you to Agoda for
publishing that work.

## License

[Apache License 2.0](LICENSE). See also [NOTICE](NOTICE) and
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES). Any binary release (`make dist`)
must ship all three. The userspace egress gateway imports gVisor
(`gvisor.dev/gvisor`, Apache-2.0). `make licenses` records that module
in `THIRD_PARTY_NOTICES`.

This software is provided "AS IS", WITHOUT WARRANTIES OR CONDITIONS OF ANY
KIND (sections 7 and 8 of the license). You alone decide whether to use it,
and you take on all the risk, including data loss, cluster disruption or
hardware problems. Do not run it as production kubelet infrastructure unless
you accept that.
