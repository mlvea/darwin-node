# Architecture

darwin-node turns an Apple Silicon Mac into a Kubernetes node that runs
**native macOS virtual machines as pods**, with optional Linux sidecar
containers on the host.

It is not a kubelet fork and not an Orka-style control plane. It is a
Virtual Kubelet provider with a real VM runtime and a Guest Agent.
Lineage and third-party licenses: [credits.md](credits.md).

```
                    Kubernetes API server
                            │
                            ▼
                 ┌─────────────────────┐
                 │    darwin-node      │  Virtual Kubelet
                 │  ┌───────────────┐  │
                 │  │   Provider    │  │  Pod API, exec, logs, stats
                 │  └──────┬────────┘  │
                 │         ▼           │
                 │  ┌───────────────┐  │
                 │  │  Pod Engine   │  │  lifecycle, probes, hooks
                 │  └──┬───┬───┬────┘  │
                 │     │   │   │       │
                 │     ▼   ▼   ▼       │
                 │   Runtime Sidecar   │
                 │   Image   Volume    │
                 │   Net     Capacity  │
                 └─────┬───────────────┘
                       │ vsock (only agent transport)
                       │ SSH  (last resort, no agent)
                       ▼
                 ┌─────────────────────┐
                 │   macOS VM (x <= 2)  │
                 │  darwin-guest-agent │  launchd
                 │  Metal (shared GPU) │
                 └─────────────────────┘
```

With `--vm-supervisor` left at its default `off`, the runtime box above
creates the `VZVirtualMachine` inside the agent process. `--vm-supervisor=on`
replaces that box with a Unix client. Each VM then lives in the same
signed binary started as `--role=supervisor --slot=0` or `--slot=1`.
The agent still watches Kubernetes and serves `:10250`. The supervisor
does not pull images, watch the API server, or listen on that port.
See [Per-VM supervisor](#per-vm-supervisor).

## Hybrid pods

```
spec.containers[0]     ->  macOS VM via Virtualization.framework
spec.containers[1..]   ->  host Docker (or future containerd) sidecars
spec.initContainers    ->  host-side only (sequential); no extra VM boots
```

This is the unique capability. A typical CI pod is a macOS VM plus a logging
or artifact sidecar.

## 2-VM hard cap

Apple's EULA and XNU (`hv_apple_isa_vm_quota`) allow two concurrent macOS
VMs per host. darwin-node:

- Advertises `pods=2`, `darwin.node/vm=2`, and `darwin.node/vm-slot=2`
  (capacity and allocatable follow `--max-vms`)
- Does not inject a resource request. Pods request `darwin.node/vm-slot: 1`.
  The optional Helm MutatingAdmissionPolicy adds that request on
  container 0 when `runtimeClassName` is `darwin-vm`. The RuntimeClass
  carries the static tolerations, including
  `darwin.node/os=macos:NoSchedule`, and `kubernetes.io/os=darwin`.
  See [scheduling](scheduling.md).
- Publishes `darwin.node/os=macos:NoSchedule` on every node, including
  when `--disable-taint` drops `virtual-kubelet.io/provider` and
  `darwin.node/macos`. The node label stays `kubernetes.io/os=darwin`.
  A pod tolerates it with key `darwin.node/os`, operator `Equal`,
  value `macos`, effect `NoSchedule`. Which images and CPU/memory sums
  `CreatePod` accepts are in [admission](admission.md).
- **Rejects** a pod when every slot is held by a running VM and nothing
  warm can be reclaimed (`VMCapacityExhausted`). It does not queue.
- Does not taint `darwin.node/vm-full`. A stale taint is removed on the
  next node status publish. `VMCapacity` stays informational.

See [ADR 0006](adr/0006-capacity-2vm.md).

## Host memory budget

Node capacity memory is the host probe's physical RAM. On darwin that
probe and the startup check both read `hw.memsize`. Allocatable memory
is capacity minus `--reserved-memory` (default `12Gi`, previously
`4Gi`): 36Gi on a 48Gi host. `--slot-memory-cap` (default `18Gi`) is
the maximum guest RAM of one VM. It is not subtracted from allocatable
a second time.

`CreatePod` compares container 0's memory request with that cap before
it compares the pod with allocatable. A request above the cap is
`VMBudgetExceeded`. An empty request stays 4Gi. A request below 512Mi
is raised to 512Mi. Sidecar requests do not increase the guest RAM
`VMResources` gives the VM. The allocatable comparison still sums
container memory requests.

On darwin, `Validate` refuses to start when reserved memory plus twice
the slot cap is greater than `hw.memsize`. Equality is allowed. The
factor of two is the two VM slots, not `--max-vms`. A host smaller
than 48Gi must lower one or both flags. A process that cannot read
physical RAM skips the comparison. Detail:
[memory-reservation.md](memory-reservation.md).

## Warm VM pool

`--warm-slots=N` keeps up to N pre-booted, agent-ready guests in slots
that pods do not currently need (default image source: the most recently
booted image, or `--warm-image`). A pod whose image matches and whose
primary container mounts nothing adopts a warm VM and skips the cold
boot entirely. Invariants:

- Warm VMs acquire real slots from the same fail-closed table.
- Adoption requires the same image ref and the same vCPU and memory the
  pod requested. The default request is 2 vCPU and 4 GiB, which is the
  size the pool boots.
- A real pod cancels an in-flight warm boot and evicts a pooled guest it
  cannot adopt. A crashed warm VM is removed. A failed warm boot waits
  1s, doubling to 30s.
- Rejection still happens once no warm entry and no in-flight warm boot
  remain and every slot is held.

## VM identity

A cold boot leaves the image config's `machineIdData` unused. That field
is a template baked at image build time. `preparePlatform` mints one
`vz.NewMacMachineIdentifier` and `vmidentity.ColdBoot` keeps the image
value only so a minter that returns those same bytes fails the boot. The
platform is configured with the minted object. The image bytes are not
decoded into it.

`ColdBoot` clonefiles the golden aux to
`<pod dir>/ephemeral/slot-<0|1>/<pod-uid>/aux.img`. `Machine.Stop` removes
that file. The golden image stays. A missing path, an empty file, or a
symlink is refused before the copy, so a failed boot does not leave an
aux behind. There is no flag. `VMSpec` has no slot index. The vz runtime
asks for slot 0, and the pod UID keeps the two concurrent clones apart.
A warm adoption does not cold-boot again, so the pod keeps the identifier
that VM's cold boot already minted.

Virtualization.framework publishes no vmgenid. This tree does not restore
a saved VM. Detail: [vm-identity.md](vm-identity.md). The per-job keychain
is [guest-keychain.md](guest-keychain.md).

## Guest Adopt

`Adopt` is a guest-agent method on protocol 1. It is separate from
`supervisor.Adopt`, which reattaches the node-agent to a slot socket.

`runConnected` dials the agent and then calls `Engine.reseedGuest` before
`Materialize` and before `Workload`. A warm-pool handoff uses that same
path. The step order on that path is Adopt, volume placement,
`EphemeralKeychain`, then Workload. `restartVM` calls Adopt again after
the new dial, then installs the keychain and starts the workload, and
then rematerializes copy-mode volumes: a VM restart is a new boot.
`recoverAgent` redials a dropped session and does not call `Adopt` or
install another keychain. Reattaching a live supervisor (`runRecovered`)
redials the guest that is already running and does not call `Adopt` or
guest `Materialize`. It sends `EphemeralKeychain` and `Workload` once
when the handshake says the workload has not started. Detail:
[guest-keychain.md](guest-keychain.md).

The guest stays untrusted. The host checks `reseed_ok`, a 32-byte sample
that is not all zeros, a constant-time proof
`SHA256(host_entropy_64b || sample)`, a guest clock within 500ms of the
host, and a UUID-shaped `io_platform_uuid`. A sample this engine has
already accepted is rejected. The engine keeps 1024 samples and then
drops the oldest. Entropy and samples stay out of pod status text.
`Adopt` reports `io_platform_uuid` and does not rotate the ECID.

A guest that omits capability `adopt`, or that answers `unknown_method`,
fails the pod. `DARWIN_NODE_ALLOW_LEGACY_GUEST=1` or `true` skips only
that case, and the same missing-method case for `ephemeral-keychain`,
and logs a warning. Default off. The variable is read in the
engine. It is not a field on the node config. A bad proof still fails
the pod, and a failed keychain create, unlock, default, search list, or
hide still fails the pod. `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM=1` or
`true` forces the in-memory Adopt and keychain platforms in
`darwin-guest-agent`. SimVZ sets it when it execs the test child. The
launchd job inside a VM image does not set it. Detail:
[guest-adopt.md](guest-adopt.md) and
[guest-keychain.md](guest-keychain.md).

## Cache volumes

Pod annotations `cache.darwin.node/<name>: <absolute-guest-path>`
declare persistent caches. The host restores each one into the pod dir
with APFS `clonefile` (CoW) and shares it over virtio-fs at the
annotated path (link placement). The share is read-only unless the pod
sets `cache-write.darwin.node/<name>: "true"` and `--cache-writers`
names its namespace or `namespace/serviceaccount`. The cache of an
allowed writer that exits 0 is cloned back into
`<cache-dir>/cache-store/<ns>/<name>/` before the pod directory is
removed, including a workload that ends by itself. A failed exit, a
kill, and a delete of a pod that is still running leave the previous
store. Failed starts never snapshot. The commit clones to `<store>.tmp`
and renames it into place. A write annotation outside the allowlist
emits `CacheReadOnly` and the share stays read-only. No new guest
protocol; no PVC/CSI. The guest-side check that a read-only virtio-fs
mount cannot be written is hardware-pending. Details:
[cache-volumes.md](cache-volumes.md).

## Guest network

v1 pods are egress-only. The pod has no cluster-routable IP and is not
a Service backend. `--network-mode=nat` (the default) attaches
`VZNATNetworkDeviceAttachment` when the VM is created in the agent
process. `--vm-network` is a separate flag. It is not `--network-mode` or
`DARWIN_NODE_NETWORK_MODE`. It defaults to `nat`.
`userspace`, or `DARWIN_NODE_VM_NETWORK=userspace`, runs
`pkg/supervisor/netgw` inside that slot's supervisor: a gVisor
netstack, DHCP, ARP, DNS, and a dial-time policy. `CheckStartup`
rejects that mode on the agent role when `--vm-supervisor` is off.
That is the only rejected combination. The supervisor role accepts
`userspace` on its own.
Outbound TCP and UDP are NAT'd by dialing host sockets. The guest lease
is `100.64.0.2`. Gateway and DNS are `100.64.0.1`. ICMP is not
forwarded. IPv4 fragments are dropped.

The node agent still receives a dup of the NIC descriptor on the
existing `AttachChannels` message. It must not read that descriptor
while the gateway runs. Guest Ethernet is parsed only in the
supervisor. `deploy/launchd/io.darwin-node.node.plist` passes
`--vm-network` `nat`. Change that string to `userspace` and also set
`--vm-supervisor=on` plus a run directory. Do not set
`DARWIN_NODE_VM_NETWORK` in that plist while the flag is present. The
historical slot plists pass `nat` too; do not install them. A
supervised agent removes those jobs. The agent appends
`--vm-network=userspace` on the spawn path when userspace is on,
because launchd does not inherit the agent environment. On `nat` the
spawn command does not append the flag. There is no Helm value. See
[vm-network-opt-in.md](vm-network-opt-in.md).

With the supervisor on and `--vm-network` left at `nat`, the supervisor
still uses a file-handle NIC and does not start the gateway, so that
guest has no host network. NAT stays the default until the Mac Mini
checks in [egress-gateway.md](egress-gateway.md) pass. Those checks
have not been run.

With `--vm-network=userspace`, `pkg/netpolicy` compiles a versioned
`NetPolicySnapshot` (cluster DNS, ready Service backends, and egress
allows) and the agent pushes it on `ctrl.sock` after `StartVM`'s
adopt, on `Recover` and re-adopt, and when the hash changes.
`pkg/supervisor/netgw` applies `Policy` and `Cluster` under one lock.
The compiler starts only in that mode, and only when a list of pods,
namespaces, services, nodes, endpointslices, and network policies is
allowed. A supervisor that omits capability `netpolicy` fails a new
pod before `StartVM`: phase `Failed`, reason
`UserspaceNetPolicyUnsupported`, no VM, and the pod does not stay
`Pending` with reason `BackOff`. A VM that is already running is held
without `StopVM` until that supervisor exits. A snapshot push that
fails for any other reason, after `StartVM`, stops the VM and the
engine retries the boot. NAT does not compile or push. When a Service selector or an ingress
NetworkPolicy matches a pod on this node, the provider records Warning
`EgressOnlyNodeV1` and still admits the pod. The chart grants get,
list, and watch on pods, services, endpointslices, network policies,
and namespaces, plus list and watch on nodes, only when
`rbac.identity=serviceaccount`. The default node identity does not get
those rules. A real `VZFileHandleNetworkDeviceAttachment` and
hardware-gate stage 3 remain Mac Mini checks. See
[network-policy-snapshot.md](network-policy-snapshot.md) and
[netpolicy-push.md](netpolicy-push.md).

Hardware-gate stage 3 scores `TestHW_MultiTenantNetworkIsolation` from
JSON. It skips unless the host is Apple silicon,
`DARWIN_NODE_USERSPACE_GATEWAY=1`, and
`DARWIN_NODE_HW_GATE_NET_RESULT` is set.
`DARWIN_NODE_HW_GATE_EXECUTE=1` without a result refuses to pass.
`./scripts/hw-gate.sh --stage 3` exits 1 on a failed scorecard and
exits 2 while the older stage 3 skeletons still skip. The scorecard
does not attach `VZFileHandleNetworkDeviceAttachment` and does not
cover snapshot enforcement. Nothing in that stage has run on a Mac
Mini. See [hardware-gate.md](hardware-gate.md). This module requires
Go 1.26.3.

## hostPort and attach

`hostPort` is a userspace TCP proxy in `pkg/hostport` from the host port
to `PodIP:containerPort`. Pod teardown calls `Release` when the pod is
deleted or has failed. That closes the pod's listeners and every
connection still spliced, so a removed hostPort does not leave the guest
dialed. When one side ends, the proxy half-closes the other and fully
closes both after 5 seconds. A dial to the guest gives up after 5
seconds. One pod may hold 256 connections and the node 512, counting a
dial that has not finished. The next connection is closed and is not
dialed. There is no flag for these bounds. UDP is rejected.

`kubectl attach` returns
`attach is not supported; use kubectl exec or kubectl logs -f` for the
VM container and for a sidecar. The guest agent can exec a new process
and can follow the workload log. It has no RPC that joins the running
workload's stdio, so attach does not start a shell.

## Interactive exec, follow logs, console

- Exec: `ExecReq.Stdin/TTY` + client->agent stream frames
  (`ExecStdin`, `TtyResize`) ride the same envelope ID as the request.
  The agent routes them through a per-connection upstream router; TTY
  execs run under a real PTY (`creack/pty`) so control bytes reach the
  guest line discipline.
- Logs: `LogsReq.Follow` subscribes to the guest `LogBuffer`; appends
  stream until the client disconnects. Slow followers drop rather than
  block the buffer.
- Console: with `--serial-console`, vz attaches a serial port backed by
  pipe pairs (`FileHandleSerialPortAttachment`). The engine bridges it
  to `darwin-console-<hash>.sock` in TempDir; `darwin-node console`
  dials and enters raw mode. Independent of agent and SSH by design.
  The supervised machine does not expose that socket.
  `--serial-console` on the in-process runtime is unchanged.
- Serial log: every VM `pkg/runtime/vz` creates on darwin/arm64 also
  gets a `VZVirtioConsoleDeviceSerialPortConfiguration`. Guest output
  is copied to `<cache>/pods/<uid>/serial.log` when the disk path's
  parent directory is named `overlay` (`podDirectory` strips that
  component). The file is mode 0600 and rotates at 16 MiB
  (`16 << 20` bytes) to `serial.log.1`, also mode 0600. `Stop` waits
  at most 2 seconds for that copy, then closes the host read end so
  the copy can finish. Confirming firmware or kernel bytes from a
  real guest is hardware-pending. See
  [HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md).

## Pod disk clone

`image.CloneOverlay` creates the pod directory with `mkdir` (mode
0700) and `clonefile(2)` of `disk.img` and `aux.img` one file at a
time (`CLONE_NOFOLLOW` on darwin). It does not clone the image
directory. A symlink or directory source is refused. On darwin,
`ENOTSUP` returns an error that says a full copy was refused.
Non-darwin byte-copies through `internal/clonefile.File`, which is
the copy path in that package where `clonefile(2)` does not exist. A
failure removes the directory this call created. An existing
destination is left in place. Detail:
[pod-disk-clone.md](pod-disk-clone.md).

## VZ trace

`--vz-trace-out` / `DARWIN_NODE_VZ_TRACE_OUT` is off unless set. The
vz runtime opens that path with `O_EXCL` at mode 0600 when the runtime
is constructed. A failed open is returned from `Create`. Later JSONL
write errors are discarded, so they do not fail `Start` or `Stop`.
Records follow the hardware schema in
`pkg/vzcontract/testdata/vz_traces/hw/`. The agent token is replaced
with `[redacted]`. `observe` appends `completion_handler` after the
`state_change` notifications this process drained and does not set
`order`. `request_stop` is written for a graceful `RequestStop` and is
not an action `vzcontract.CheckTransitions` accepts. Detail:
[vz-trace.md](vz-trace.md).

## Delta images

A delta dir carries `delta.json` plus `<name>.patch` files: flat
[offset][len][data] records at 4 MiB granularity. `ApplyDelta`
digest-verifies the base, clonefile-clones it, patches in place,
truncates to target size, and verifies the result SHA-256, so patch
correctness is checked end to end on every apply. Output is an ordinary
image dir consumable by the engine's normal resolve path.

The pull path understands delta artifacts natively (see
[delta-images.md](delta-images.md)): the base resolves through the same
single-flight cache, and a failed apply never leaves a partial entry.
With `--image-policy` set, the target manifest is signature-checked
before any blob is copied. See [image-policy.md](image-policy.md).

## Graceful shutdown

SIGTERM/SIGINT start a drain bounded by `--shutdown-grace-period`
(default 60s): new creates are rejected, every pod is deleted through
the normal path (preStop, guest shutdown RPC). A named cache is written
back only when that workload already exited 0 and the pod may write it.
Each pod uses its `terminationGracePeriodSeconds`. The warm replenisher
is paused for the duration; freed slots serve departing pods. Pods still
running when the budget expires are force-stopped by `Engine.Close`,
which releases their slots and does not replace a cache that has not
exited 0. A Create, Start, Stop, or
RemovePod that has not returned after 30 seconds does not hold that
close: the error is logged, and the slot stays held until the call
returns and the normal path releases it. A second signal cancels the
rest of that drain and still runs `Close` before exiting 130. A crash
still skips the stop; the next process reclaims leftover pod directories.
That reclaim is the in-process runtime (`--vm-supervisor` left off). With
the flag on, a supervisor that is still alive is reattached. A dead
supervisor on this boot stays on the node-restart settlement. A
recorded host reboot settles `restartPolicy: Never` as `HostRebooted`
without waiting on the dead-man. See
[Per-VM supervisor](#per-vm-supervisor).

## Per-VM supervisor

A `VZVirtualMachine` cannot outlive the process that created it. The
default, `--vm-supervisor=off`, keeps that VM in the agent, so a crash
or upgrade stops it. `--vm-supervisor=on` moves each VM into
`darwin-node --role=supervisor --slot=N` (`N` is 0 or 1). The two
processes speak a versioned Unix protocol on `<run dir>/slot-N.sock`:
`StartVM`, `InspectVM`, `PauseAndSaveVM`, `StopVM`, and
`AttachChannels`. `AttachChannels` passes two `SCM_RIGHTS` descriptors:
the supervisor's end of the datagram socketpair used as
`VZFileHandleNetworkDeviceAttachment`, and a connected stream toward
the guest agent. The supervisor does not parse the guest protocol.

Do not install `deploy/launchd/io.darwin-node.slot-0.plist` or
`slot-1.plist`. Those files are the historical persistent form
(`RunAtLoad` true, `KeepAlive` `{SuccessfulExit=false}`, run directory
`/var/lib/darwin-node/run`). `--vm-supervisor-spawn=launchd` writes
`/var/run/darwin-node/io.darwin-node.slot-N.plist` (mode 0600) with
`KeepAlive` false and no `RunAtLoad`. Create `/var/run/darwin-node`
mode 0700, owned by the GUI user, before that spawn mode. launchd does
not create the directory. `/var/run` is wiped on reboot, so those jobs
are not reloaded. When the process starts with `--vm-supervisor=on`, it
deletes installed copies of the two slot filenames from
`~/Library/LaunchAgents`, `/Library/LaunchAgents`, and
`/Library/LaunchDaemons`, and bootouts those labels in the GUI and
system domains. `io.darwin-node.node.plist` is not deleted and is not
booted out. Until that process starts, an already-installed persistent
slot job can still respawn a supervisor with no VM. Default spawn
remains subprocess. See [host-reboot.md](host-reboot.md) and
[installation.md](installation.md).

The supervised adapter calls `supervisor.Adopt` on first attach and on
`Recover`: a fresh `AttachChannels` Connect over `SCM_RIGHTS`, never a
saved fd. Supervisor death is `SlotLost` / `VMFailed` with message
`supervisor lost` within about 2 seconds. The watch is edge-triggered
epoll on Linux and kqueue on Darwin, and it does not wait for the
dead-man switch. With `--vm-supervisor` on, `Engine.Recover` calls that
adapter `Recover` before it deletes unheld pod directories. The metrics
wrapper forwards the call. A live supervisor whose lease matches
`cache/pods/<uid>` is reattached as `Running`: the slot stays held, the
disk and `control/agent-token` stay, the guest is redialed through the
adopted fd, and no new VM is booted. The restart count already on the
pod is kept, and so is `status.startTime` when it is set. Init is not
applied again. The workload is sent once when an equal-major handshake
says it has not started, and is not sent again when that handshake says
it already started. Sidecars are created again. A wire-major mismatch,
a supervisor with no wire major, or a protocol-major rejection does not
stop the VM: the slot stays held and the node is cordoned
`SupervisorVersionSkew` / `WireMajorMismatch` until that supervisor
exits. The node is made schedulable again only while
`darwin-node.io/cordoned-by=supervisor-skew` is still set. An operator
cordon is left in place. An operator who clears `spec.unschedulable`
during the hold is not cordoned again. The write is a JSON patch of
the Node object, not `nodes/status`. A denied patch leaves a new
cordon unset and leaves one this agent already took in place.
`--rotate-client-certificates` does not attach the node client:
`cmd/darwin-node` does not call `SetSkewNodeClient` after the CSR is
signed, so that hold does not clear an operator cordon or a previous
skew cordon.
Detail: [vm-supervisor-versioning.md](vm-supervisor-versioning.md). A dead
supervisor on this boot keeps the node-restart settlement (`Never` stays
`Failed` / `NodeRestarted`, slot free, disk removed; `Always`,
`OnFailure`, and an empty policy receive one restart credit and boot
again). A host reboot is separate. When a pod reaches `Running`, the
engine writes `cache/pods/<uid>/started` (mode 0600, in the existing pod
cache) with `kern.boottime` and `host_boot_id` when the kernel has one.
That file adds no privilege. `Recover` reads it before any supervisor
dial. If every pod directory records a different boot, `Recover` does
not dial, does not wait on the five-minute dead-man, and does not
acquire the slot. `restartPolicy: Never` is settled `Failed` with reason
`HostRebooted` and exit code 1. `Always`, `OnFailure`, and an empty
policy are not marked `HostRebooted`; they keep the one-restart credit
and boot again. A missing ledger, `{}`, unreadable JSON, a `pod_uid`
that does not match the directory, or a current boot that cannot be
read stays on `NodeRestarted`. A mix still dials the legacy slot; the
rebooted slot's lease is removed and that slot is not dialed. The lease
`host_boot_id` fence is unchanged and still rejects a reused PID on the
same boot. That check runs only when `Recover` is dialing. See
[host-reboot.md](host-reboot.md). A supervisor with no
matching pod directory is stopped and its slot is released. A
supervisor lost while the pod is `Running` is reason and message
`supervisor lost` on the pod. Restart policy does not boot a
replacement, and the slot is released once. Any other unexpected stop
is still the engine's `macOS VM Failed unexpectedly`. The flag stays
default off. With it off, `Recover` returns no machines. The
started-ledger classification still runs, so a recorded host reboot
still settles `Never` as `HostRebooted`.
`Connect` during `Start` on real Virtualization.framework is
hardware-pending. The guest agent still dials the host, while
`AttachChannels` dials the guest, and those meet
when the guest listens. The datagram descriptor is handed to the agent. The agent must not
read it. With `--vm-network` left at `nat`, it is not bridged, so a
guest booted with the flag on has no host network.
`--vm-network=userspace` runs the gateway inside the supervisor. See
[Guest network](#guest-network). The lease does not store the guest-agent token. On reattach
the engine reads `cache/pods/<uid>/control/agent-token`. `PauseAndSaveVM`
returns the framework error on macOS 13; the save API is macOS 14, and
the minimum stays macOS 13. LaunchAgents, `launchctl`, and these
Virtualization.framework calls are hardware-pending. The plist text is
what CI checks. The engine half is
[vm-supervisor-recovery.md](vm-supervisor-recovery.md).

`--vm-supervisor` stays default off until a Mac Mini passes the
file-descriptor, App Nap, and `kickstart -k` checks in
[vm-supervisor-hardening.md](vm-supervisor-hardening.md). Lease JSON
includes `host_boot_id` (the host boot session, separate from the VM
`boot_id`) and `supervisor_proc_start` (the OS start time of the
supervisor pid). `supervisor.Adopt` rejects a lease that omits either
field before it dials, and that pid is not signalled. `Recover` then
asks a supervisor that is still listening to `StopVM` and deletes the
lease, so the VM is not reattached. The hello/ready handshake and
`ProtocolMajor` 1 are unchanged.

`Machine.Stop` may spend the pod's termination grace in a clean guest
shutdown and then hang inside `VZVirtualMachine.Stop`. The hang cap is
added to that grace. The supervisor waits grace plus 10s and then exits
1. The node-agent waits grace plus 12s, sends `SIGKILL`, and waits until
the process has exited before it releases the slot. A pid whose host
boot id or OS start time does not match the lease is not killed.

A supervisor the agent spawns (`--vm-supervisor-spawn=subprocess`, the
default) has stdin `/dev/null` and appends stdout and stderr to
`<run dir>/slot-N.supervisor.log` (mode 0600). The parent closes its
copies after `Start`. Slot LaunchAgents still log under
`/var/log/darwin-node/`. The node plist
`deploy/launchd/io.darwin-node.node.plist` sets `AbandonProcessGroup`
and `ProcessType` `Interactive`, so `kickstart -k` leaves supervisor
sessions running and App Nap does not defer the agent heartbeat. Those
two checks, and the fd-flatness check, are hardware-pending. The plist
is installed as a LaunchDaemon; see [installation.md](installation.md).

The operator notes, the 103-byte macOS socket-path limit, and the
install steps are in [vm-supervisor.md](vm-supervisor.md) and
[installation.md](installation.md). The decision is
[ADR 0010](adr/0010-per-vm-supervisor.md).

## Cluster startup

A process that joins a cluster calls `clusterClient` in
`cmd/darwin-node/run.go` before virtual-kubelet registers the node.
With `--rotate-server-certificates` and `--rotate-client-certificates`
both off, that loads `--kubeconfig` once through
`nodeutil.ClientsetFromEnv` and does not create `--cert-dir`. The
kubelet serving files still reload when their mtime or size changes.
That is the previous code. The ServiceAccount kubeconfig remains the
default.

With `--rotate-client-certificates`, a `certificate.Manager` in
`pkg/nodecert` requests signer
`kubernetes.io/kube-apiserver-client-kubelet` using
`--bootstrap-kubeconfig`. The manager sits in this cluster-startup
path. Startup waits until the certificate exists, then API calls run
as `system:node:<nodename>` in `system:nodes`, so NodeRestriction and
the Node authorizer can apply. Later rotations build a new HTTP
transport for requests that start after the swap. A request already
inside `RoundTrip`, including a pod status write, stays on the
transport that started it and is not dropped. darwin-node does not
approve the CSR.

`run` calls `engine.New`, which calls `Recover`, before `clusterClient`.
With `--rotate-client-certificates`, `clusterClient` returns only after
the CSR is signed. Nothing after that calls
`(*engine.Engine).SetSkewNodeClient`. A supervisor-skew hold in that
process never reads the Node. See
[vm-supervisor-versioning.md](vm-supervisor-versioning.md).

`--rotate-server-certificates` starts a second manager for signer
`kubernetes.io/kubelet-serving`. Startup does not wait for that
certificate. See [node-certificates.md](node-certificates.md) and
[kubeconfig-rotation.md](kubeconfig-rotation.md).

## Linux stand-in

[simvz.md](simvz.md) is `pkg/runtime/simvz`, a `runtime.Runtime` that
opens real sockets so the engine can boot, dial, and stop a VM on
Linux. `--runtime` still selects `vz` or `fake`. SimVZ is not wired to
that flag.

## Package map

| Package | Responsibility |
|---|---|
| `pkg/provider` | Virtual Kubelet `PodLifecycleHandler` |
| `pkg/engine` | Pod state machine, restart policy, hooks, probes |
| `pkg/runtime` | VM interface |
| `pkg/runtime/vz` | Virtualization.framework (`darwin/arm64`). Cold boot calls `pkg/vmidentity`. Per-VM `serial.log` and the opt-in JSONL trace live here |
| `pkg/vmidentity` | Per-pod machine identifier and private NVRAM clone. No Virtualization.framework import, so Linux tests run it. See [vm-identity.md](vm-identity.md) |
| `pkg/runtime/fake` | In-process VM for tests |
| `pkg/runtime/simvz` | Linux stand-in that opens real sockets. See [simvz.md](simvz.md). Not selected by `--runtime` |
| `pkg/runtime/supervised` | Agent-side adapter for `--vm-supervisor=on`. First attach and `Recover` call `supervisor.Adopt` (a fresh Connect over `SCM_RIGHTS`) |
| `pkg/supervisor` | Slot control socket, `supervisor.Adopt`, boot lease, peer-uid check, edge-triggered death watch. See [vm-supervisor.md](vm-supervisor.md) |
| `pkg/supervisor/netgw` | Per-slot userspace egress gateway (gVisor netstack, DHCP, ARP, DNS, dial policy). Started only for `--vm-network=userspace`. See [egress-gateway.md](egress-gateway.md) |
| `pkg/netpolicy` | Compiles a versioned `NetPolicySnapshot`. With `--vm-network=userspace` the agent pushes it and `pkg/supervisor/netgw` applies `Policy` and `Cluster` under one lock. See [netpolicy-push.md](netpolicy-push.md) |
| `pkg/guest` | Agent protocol, client, server, transports |
| `pkg/capacity` | Slot table, fail-closed acquire/release |
| `pkg/image` | OCI pull/cache/verify. Pod overlays are per-file `clonefile` of `disk.img` and `aux.img`. See [pod-disk-clone.md](pod-disk-clone.md) |
| `pkg/imagepolicy` | Keyed cosign policy load and offline signature check. See [image-policy.md](image-policy.md) |
| `pkg/node` | Capacity, allocatable, conditions, labels. Capacity memory is physical RAM; allocatable subtracts `--reserved-memory`. See [memory-reservation.md](memory-reservation.md) |
| `pkg/volume` | Materialize emptyDir/hostPath/ConfigMap/Secret/projected |
| `pkg/net` | NAT/bridged, IP, MAC |
| `pkg/hostport` | Userspace hostPort proxy (half-close, 5s dial and linger, 256/512 connection caps) |
| `pkg/sidecar` | Host containers |
| `pkg/event` | Kubernetes events |
| `pkg/observability` | slog, Prometheus, OpenTelemetry |
| `pkg/config` | Flags, env, file. `--vm-network` lives in `vmnetwork.go` and `vmnetwork_startup.go` (`CheckStartup`) and is not a field of `Config` |
| `pkg/nodecert` | Opt-in CSR bootstrap and rotation for the node client and the kubelet serving certificate. See [node-certificates.md](node-certificates.md) |

## Extension points (CRDs later)

`pkg/runtime.Runtime` and `pkg/image.Store` have no Pod types on their
public surfaces. A future `VirtualMachine` CRD controller can call them
directly. The provider stays the Kubernetes *Pod* API.

## Trust boundaries

- Host agent is a privileged, entitled process (Virtualization, optional vmnet).
- With `--vm-supervisor=on`, the run directory (mode `0700`, owned by the service uid) and a same-uid peer check on the control socket are the local trust boundary for that VM. The in-process path is unchanged while the flag is off. Guest Ethernet for `--vm-network=userspace` is parsed in the supervisor, not in the agent that holds kubelet credentials. The agent must not read the NIC dup while that gateway runs. See [egress-gateway.md](egress-gateway.md).
- Guest agent runs as root *inside* the VM, not on the host. `Adopt` does not change that: the host checks the proof and rejects a reused sample. See [guest-adopt.md](guest-adopt.md).
- vsock is host-process-only. The guest agent has no TCP transport.
  Guest-reported metrics and status text are untrusted.
- Secrets exist on the host disk under a 0700 pod directory for the pod lifetime.
- Sidecars run on a per-pod Docker bridge with `no-new-privileges`. Probes dial that container's address, and the response body is not published on the pod.
