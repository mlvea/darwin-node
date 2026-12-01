# Testing

## What unit tests cover (any machine)

```bash
make test-short
```

- Capacity acquire/release, fail-closed third VM, max-vms clamp
- Guest protocol framing, handshake, exec/probe request types
- Volume materialization (emptyDir, hostPath, ConfigMap, Secret, projected)
- Pod status mapping (phases, conditions, Ready gating on agent)
- Image config parse (Darwin-Node + Agoda media types)
- Keyed cosign image policy (`pkg/imagepolicy`, `pkg/image`, `pkg/engine`): unsigned and wrong-key pulls fail before blob download, cache hits re-check `provenance.json`, a delta target is checked even when the base is unsigned, and SimVZ records `Failed` / `ImageSignatureInvalid` with no VM and no slot. A signed image booted on a Mac is still hardware-pending. See [image-policy.md](image-policy.md)
- Node capacity math (reserved CPU/memory)
- Fake runtime lifecycle (create/start/stop/IP)
- hostPort conflict detection, and loopback tests for half-close, linger, release on pod teardown, dial timeout, and connection caps (no Apple networking)
- `kubectl attach` returns an error for the VM container and for a sidecar, and does not start a shell
- Named-cache write-back only after exit 0, including the `CacheReadOnly` event when the write annotation is outside `--cache-writers`
- Adopt/delete soak on the fake runtime (`pkg/soak`): both VM slots, cache
  snapshot after exit 0 and restore, fd/dir/slot drift, a refused third VM,
  recovery after an injected start failure
- Per-VM supervisor control socket on Linux, with the fake runtime over
  real Unix sockets (see below). This does not boot launchd or
  Virtualization.framework
- Cold-boot identity in `pkg/vmidentity`, and guest Adopt in
  `pkg/vzcontract/uniqueness_test.go` (see below)
- macOS-only admission and the always-on OS taint:
  `pkg/provider/admission_test.go` and `pkg/node/taint_test.go`. The
  rules are in [admission.md](admission.md)
- SimVZ kubelet conformance (`pkg/kubeletconformance`, 25 cases) runs on every `go test`, including `-short` and `-race`. The harness forwards `Stop` with grace 0 and does not take a lock around `Stop`. Cleanup waits only for the boot generation captured when the machine entered `Stopping`. See [kubelet-conformance.md](kubelet-conformance.md) and [simvz.md](simvz.md).
- Guest idle deadline in `pkg/guest`. Tests inject a clock (`idleClock`
  in `pkg/guest/idle.go`). A nil clock is the wall clock. `IdleMS` on
  the wire is unchanged, and no operator setting changed

## Per-VM supervisor

`--vm-supervisor` defaults to `off`. Linux tests drive a supervisor with
the fake runtime over a real Unix socket. They cover the handshake, a protocol-major rejection that holds the
slot instead of stopping the VM, all five RPCs (`StartVM`, `InspectVM`,
`PauseAndSaveVM`, `StopVM`, `AttachChannels`), `SCM_RIGHTS` descriptors
that can be written on one end and read on the other, reattach that
leaves the VM running, a lease mismatch and a deleting pod leading to
`StopVM`, peer-uid rejection, `ENOTCONN` (the connection closes, and
that is not an auth failure), the dead-man timer, and goleak plus
fd-count checks. The adapter's `Recover` and the lease check are in
that set. With `--vm-supervisor` on, `pkg/engine` startup calls that
`Recover` before it deletes unheld pod directories. The metrics wrapper
forwards the call. With the flag off, the wrapper returns no machines
and the node-restart settlement is unchanged. See
[vm-supervisor-recovery.md](vm-supervisor-recovery.md).

A node-agent restart re-adopts through `supervisor.Adopt`
(`pkg/supervisor/session.go`). Adopt dials, fences the lease, and calls
`AttachChannels`. The guest fd is a fresh Connect passed with
`SCM_RIGHTS`. A saved fd is not reused. `pkg/runtime/supervised` calls
Adopt on the first attach and on `Recover`. `Recover` does not spawn a
supervisor. A wire-major mismatch, a supervisor that sends no
`wire_major`, and a protocol-major rejection hold the slot and do not
call `StopVM`. The node is cordoned `SupervisorVersionSkew` /
`WireMajorMismatch`, and made schedulable again only while
`darwin-node.io/cordoned-by=supervisor-skew` is still set. The
cordon is a JSON patch of the Node object, not `nodes/status`.
Ownership, a conflict retry, an operator precordon, an operator
uncordon, and a restart that clears only our annotation are
`TestSkewHoldRetriesPatchConflict`,
`TestRequiredNodeReadDoesNotAssumeSchedulable`, and
`TestLateNodeReadDropsAssumedOwnership` in `pkg/node`, and
`TestOperatorPrecordonSurvivesSkewRelease`,
`TestOperatorCordonDuringHoldStaysCordoned`,
`TestRestartedAgentUncordonsOwnedSkewOnce`, and
`TestOperatorUncordonDuringHoldIsNotFought` in `pkg/engine`.
Those tests use a fake clientset. They do not speak to a Node
authorizer. Chart 0.3.1's `nodes` verbs (`get`, `create`, `update`,
`patch`) are checked by `python3 deploy/helm/darwin-node/check_rbac.py`
(Helm 3). That script is not part of `go test`.
`cmd/darwin-node` does not call `SetSkewNodeClient` after
`--rotate-client-certificates` finishes, so a hold in that process
does not read the Node. Linux coverage of the slot hold is
`TestWireMajorMismatchHoldsSlotUntilSupervisorExits` and
`TestProtocolMajorMismatchHoldsWithoutStopping` in
`pkg/runtime/supervised`, and
`TestWireMajorMismatchHoldsBudgetAndCordons` in `pkg/engine`. An
equal-major re-adopt whose handshake says the workload has not started
sends the command once (`TestRecoveredWorkloadRunsOnce`). See
[vm-supervisor-versioning.md](vm-supervisor-versioning.md). Supervisor
death becomes `SlotLost` and `VMFailed` with
message `supervisor lost` within about 2 seconds. The watch is
edge-triggered epoll (`EPOLLET`) on Linux and kqueue (`EV_CLEAR`) on
Darwin. It does not wait for the dead-man switch. The contract test
sets that switch to 1 hour; `--vm-supervisor-deadman` still defaults to
5 minutes. The slot is released once. A supervisor that disappears
while the pod is `Running` is reason and message `supervisor lost`.
Restart policy does not boot a replacement. Any other unexpected stop
is still reason `VMFailed` and message `macOS VM Failed unexpectedly`.
`Connect` during `Start` on Virtualization.framework is
hardware-pending.

These paths compile for `darwin/arm64` and have not been run on Apple
hardware:

- A file-handle NIC moving frames on a Mac. The socketpair and
  `VZFileHandleNetworkDeviceAttachment` call are in place. With
  `--vm-network` left at `nat`, the agent does not bridge those frames
  to host NAT. `--vm-network=userspace` starts `pkg/supervisor/netgw`
  on that socketpair inside the supervisor. Linux tests drive a fake
  guest over a socketpair (DHCP, ARP spoof drop, DNS rebinding, host
  and `:10250` and IMDS blocks, cross-slot isolation, the conntrack
  cap). They do not attach `VZFileHandleNetworkDeviceAttachment`. The
  agent receives a dup of the NIC descriptor and must not read it
  while the gateway runs. ICMP is not forwarded and IPv4 fragments
  are dropped. The node plist and the historical slot plists pass
  `--vm-network` `nat`. `cmd/darwin-node` checks that text, and
  `hack/dev-standalone.sh` is checked for `--vm-network=nat`. Nothing
  in this path has run on a Mac Mini. See
  [egress-gateway.md](egress-gateway.md) and
  [vm-network-opt-in.md](vm-network-opt-in.md).
- `VirtioSocketDevice.Connect` on the Virtualization queue, and taking
  the unix descriptor out of the unexported `rawConn` field. `Connect`
  has no context. Today's guest dials the host, so `Connect` completes
  when the guest listens.
- `Pause` plus `SaveMachineStateToPath`. The save API is macOS 14. On
  macOS 13 the framework returns an error. The minimum stays macOS 13.
- LaunchAgents in `gui/<uid>`, `launchctl kickstart`, and codesign of
  this one binary. CI checks the plist text in `deploy/launchd/`.
  launchd and the entitlement are not exercised.

`pkg/supervisor/identity_test.go` (`linux || darwin`) covers a lease
whose `host_boot_id` or `supervisor_proc_start` does not match:
`CheckProcessLease` fails closed. That fence is unchanged: on the same
boot it still rejects a PID another process reused.
`TestEnforceStopDoesNotKillReusedPID`
in `pkg/runtime/supervised/kill_test.go` leaves that pid running.

Host reboot is covered in-process. `TestSameBootRestartReadoptsWithoutWorkload`
and `TestSimulatedRebootFailsBothPods` in `pkg/engine` are the two-pod
cases: the same boot re-adopts and does not send Workload again, and a
wiped run directory with a different recorded boot fails both `Never`
pods as `HostRebooted` with both slot tables free. The supervised
Recover tests in `pkg/runtime/supervised/host_reboot_test.go` are
`TestRecoverDoesNotDialWhenHostBootChanged`,
`TestRecoverSkipsDialWhenStartedBootDiffers`, and
`TestLegacyStartedLedgerStillDials`. `TestHostRebootFailsNeverPodsWithoutDial`,
`TestHostRebootRestartsAlwaysPodOnce`, and
`TestLegacyLedgerKeepsNodeRestarted` in `pkg/engine` cover the skip, the
one-restart credit, and a `{}` ledger. The reboot settlement returns
without waiting out the five-minute dead-man.
`TestHostRebootFailsNeverPodsWithoutDial` finishes that settlement in
under one second of wall time and does not advance its fake clock.
There is no 3-second sleep in the process. The numbered Mac Mini
checklist, including the 3-second observation window and the rule that
`SweepStaleSlotJobs` runs only when `--vm-supervisor=on`, is in
[host-reboot.md](host-reboot.md). A real reboot is hardware-pending.

Stop budgets are grace plus 10s in the supervisor and grace plus 12s in
the node-agent (`pkg/supervisor/stop_deadline_test.go`,
`TestAgentStopBudget`). `deploy/launchd/node_plist_test.go` requires
`AbandonProcessGroup` and `ProcessType` `Interactive` on the node plist.
The three Mac Mini checks in
[vm-supervisor-hardening.md](vm-supervisor-hardening.md) (fd flatness,
App Nap, `kickstart -k`) are still open.

## VM identity and guest Adopt

`pkg/vmidentity` has no build tag. Linux `go test` covers a cold boot
that discards image `machineIdData`, refuses a missing, empty, or
symlink golden aux, and copies a private `aux.img` that `Release`
removes. On Darwin that copy is `clonefile(2)`. There is no new flag.

Linux coverage of distinct host entropy and guest samples, including a
liveness restart that Adopts again, is
`pkg/vzcontract/uniqueness_test.go` (`TestGuestIdentityUniqueness`).
`TestAdoptReseedFailClosed` in that file rejects a reused sample and
does not start the workload. Ready, then Adopt, then Materialize, then
Workload, is `TestAdoptBeforeMaterializeAndWorkload` in
`pkg/engine/adopt_test.go`. `TestAdoptSampleSetEvictsOldest` shows a
full sample set drops the oldest; the engine's cap is 1024
(`adoptSampleLimit`). These tests run
on Linux. They do not boot Virtualization.framework. The Mac Mini
checklist in [guest-adopt.md](guest-adopt.md) is still open: distinct
`/dev/random` samples across two pods, a guest clock within 500ms, no
`/etc/ssh/ssh_host_*` at workload start, and the pod hostname on
HostName, LocalHostName, and ComputerName. Distinct `IOPlatformUUID`
values for two cold boots of one image are the open list in
[vm-identity.md](vm-identity.md).

`pkg/runtime/simvz` is a separate Linux stand-in that opens real
descriptors for the engine. `--runtime` does not select it. No
operator default changed. Each `Start` or `Restore` installs a boot
generation. `Stop` waits only for
the generation it captured on entry to `Stopping`, so a `Start` after
`Stopped` is published is not joined by that cleanup. The rule is in
[simvz.md](simvz.md). The conformance harness that relies on it is in
[kubelet-conformance.md](kubelet-conformance.md). The supervisor
feature write-up is [vm-supervisor.md](vm-supervisor.md).

## Guest ephemeral keychain

Linux and SimVZ cover the per-job keychain with an in-memory platform
(`pkg/guest.MemoryKeychain`). They do not call Security.framework.
`TestEphemeralKeychainBeforeWorkload` in `pkg/engine/keychain_test.go`
checks Ready, then Adopt, then Materialize, then `EphemeralKeychain`,
then Workload. `pkg/vzcontract/keychain_test.go` fails a create closed.
SimVZ installs the same in-memory directory on the in-process guest
(`pkg/runtime/simvz/keychain.go`). `cmd/guest-agent` on non-darwin
installs it too. `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM=1` selects it on
darwin, which is how the SimVZ child avoids the Mac it is running on.
The `security` checks in [guest-keychain.md](guest-keychain.md) need a
Mac.

## Node certificates

`--rotate-server-certificates` and `--rotate-client-certificates`
default to off. With both off, startup still loads the kubeconfig once
and the kubelet serving files still reload on mtime and size. The CSR
suite in `pkg/nodecert` uses a fake clientset
(`k8s.io/client-go/kubernetes/fake`) and `testing/synctest` as the
certificate manager's clock. It covers serving and client issuance,
renewal in the 70–90% window, a denied CSR, an apiserver outage through
expiry, cert-directory modes, and a symlink that must stay inside the
directory. `TestClientRotationDoesNotDropInflightPodStatus` keeps an
in-flight pod status request on the certificate that started it.
`cmd/darwin-node/certs_test.go` covers startup wiring, including the
flag-off path. Approving a CSR on the Mac Mini, for
`kubernetes.io/kube-apiserver-client-kubelet` and for
`kubernetes.io/kubelet-serving`, is still manual. See
[node-certificates.md](node-certificates.md).

## FuzzNodeLifecycle

`FuzzNodeLifecycle` (`pkg/provider/lifecycle_fuzz_test.go`) drives the
virtual-kubelet provider on SimVZ. Each input is a sequence of pod
create, delete, guest crash, start failure, process restart, and node
drain. The engine probe and start-backoff clock is a virtual clock.
Guest redial still uses the wall clock; the fuzzer shortens that delay
and restores the production values when the input ends. The committed
seeds are `pkg/provider/testdata/fuzz/FuzzNodeLifecycle`.

After every step, after drain, and after shutdown, the test checks six
invariants:

1. Running VMs stay at or below 2. `darwin.node/vm-slot` capacity and
   allocatable stay at 2. After drain, both slots are free and no VM is
   running.
2. When nothing is running, the process fd count is back within 8 of
   the baseline taken before boot (the same slack the soak census uses).
3. `go.uber.org/goleak` is clean once the node is idle, and again after
   the step goroutine has exited.
4. No per-pod directory remains for a pod that is gone, no SimVZ clone
   directory sits outside the live set, no `.tmp` or `.old` snapshot is
   left, and the process has no new child.
5. A pod that has reached Succeeded or Failed does not return to
   Running or Pending. A Never pod, or a pod that was already terminal,
   stays down across a process restart.
6. Each step runs under `vzcontract.PhaseDeadlines`
   (`DefaultPhaseDeadlines`). A control-plane ping must return within 5s
   of wall time. Cold boot is a 90s budget to vsock Ready, and StopVM is
   15s. Those two are phase budgets on the SimVZ virtual clock, so a
   manual clock fails an overrun without sleeping the fuzzer. Create and
   process restart use the cold-boot budget. Delete, drain, and shutdown
   use the StopVM budget. A guest crash or a start failure has no phase
   budget; the 5s ping still applies, and a phase whose virtual clock
   does not advance inside that 5s is the same control-plane failure.
   On expiry the watchdog dumps every goroutine stack and fails the
   input. A hardware run reuses the same struct as wall-clock limits.
   See [simvz.md](simvz.md) and [vzcontract.md](vzcontract.md).

The fault-free subset, with no guest crash and no start failure, is
`pkg/provider/testdata/fuzz/node_lifecycle_hardware.jsonl`. That list is
a replay a Mac Mini can run later. It is not `scripts/hw-gate.sh`.
`TestNodeLifecycleHardwareReplay`
(`pkg/provider/hardware_replay_darwin_test.go`, built with
`darwin && arm64`) skips unless `DARWIN_NODE_VZ_HARDWARE=1`. With that
variable set, the test still does not drive Virtualization.framework: it
fails and names the list, so a Mac Mini run is not reported as a pass.
Linux CI does not compile it. This replay is hardware-pending.

## Soak

```bash
make soak                  # fake runtime, 4 cycles, any OS
make soak SOAK_CYCLES=8
make soak IMAGE=out/macos-15                 # 24h, Apple Silicon, baked image
make soak IMAGE=out/macos-15 SOAK_CYCLES=1   # one real cycle
```

`make soak` without `IMAGE` is the CI-safe path: it does not boot
Virtualization.framework. The 24h command is the production gate from
[stability.md](stability.md). Details and the drift checks live there.

## What requires Apple Silicon hardware

The staged Mac Mini gate is `scripts/hw-gate.sh`. It is pull-based: an
operator runs it on the Mac. There is no GitHub self-hosted runner for
it. Exit 0 means the requested stages passed, exit 1 is the first failed
stage, and exit 2 means the script stopped at a hardware-pending stage.
Stage 0 codesigns `bin/darwin-node` and `bin/darwin-vm-supervisor`
(`DARWIN_NODE_SUPERVISOR_BIN` overrides the supervisor path). The
procedure, and the older `make test-hardware` checklist, are in
[HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md) and
[hardware-gate.md](hardware-gate.md). A green CI job is not a hardware
pass. The shipped SimVZ latency file
`pkg/runtime/simvz/testdata/latency_example.jsonl` is placeholder data
(`source` `example`); it was not measured on a Mac.

```bash
make sign
cp bin/darwin-node bin/darwin-vm-supervisor
ulimit -n 65536
./scripts/hw-gate.sh --stage 0
```

`make soak` with no `IMAGE`, and `go test` on Linux, stay green without
that gate. They do not mark it done.

Stage 3 also runs `TestHW_MultiTenantNetworkIsolation` before the older
skeletons. The scorecard covers ARP spoof of the neighbour and the
gateway, dials to `127.0.0.1:10250`, `<HostIP>:10250`, `<HostIP>:22`,
`<HostIP>:5900`, `169.254.169.254:80`, and the other slot, a 256-MAC
DHCP exhaustion loop, DNS rebinding into `127.0.0.0/8` and
`10.0.0.0/8`, public HTTPS in both slots, and more than 300 sequential
boots that each received an address. Linux CI scores fixture JSON, the
Ethernet/ARP/DHCP codec (including fuzz seeds), a fake guest over a
datagram socketpair, and the skip decision. It does not boot a VM.

The darwin test skips unless the host is `darwin/arm64`,
`DARWIN_NODE_USERSPACE_GATEWAY` is `1` or `true`, and
`DARWIN_NODE_HW_GATE_NET_RESULT` points at the assembled JSON.
`DARWIN_NODE_HW_GATE_EXECUTE=1` without a result refuses to pass
(`GateRefuse`). With the gateway variable unset the test skips even
when execute is set, so a NAT or `bridge100` run is not scored as
isolation. `./scripts/hw-gate.sh --stage 3` runs that test first. A
failure is exit 1. A skip is printed and the older stage 3 skeletons
still decide the stage. Those skeletons skip, so the script exits 2
until they are real. Isolation alone can be scored with the `go test`
command in [hardware-gate.md](hardware-gate.md). Nothing in this stage
has run on a Mac Mini.

`pkg/netpolicy` tests compile a `NetPolicySnapshot` and check
`AllowGuest`. The provider test records Warning `EgressOnlyNodeV1`
and checks that `CreatePod` still accepts the pod. Linux tests push
the snapshot over a socketpair and apply it on a fake guest: VIP
translation, a direct pod IP denied, deny mode, hard denies, service
DNS, and teardown of a disallowed flow. They also cover a missing
`netpolicy` capability on a new start and on recover. SimVZ
`TestStartVMUserspaceEnforcesDenyThenRepush` drives `StartVM` with the
gateway on: an egress deny after the adopt push opens no host socket,
and a later generation allows the dial.
`TestUserspaceMissingNetPolicyFailsClosedOnSimVZ` expects the pod
`Failed` with reason `UserspaceNetPolicyUnsupported`, no `BackOff`
event, and no running VM.
`TestCheckStartupUserspaceRequiresSupervisor` covers the only rejected
startup combination: `userspace` on the agent role with
`--vm-supervisor` off. These tests do not attach
`VZFileHandleNetworkDeviceAttachment`. That attachment, and
hardware-gate stage 3, are still a Mac Mini check. The stage 3
scorecard does not include snapshot enforcement. See
[netpolicy-push.md](netpolicy-push.md).

The fault-free
`FuzzNodeLifecycle` replay list is
`pkg/provider/testdata/fuzz/node_lifecycle_hardware.jsonl`
(`TestNodeLifecycleHardwareReplay`, `darwin && arm64`). That run is
hardware-pending. See [FuzzNodeLifecycle](#fuzznodelifecycle).
The Mac Mini host-reboot procedure is the numbered checklist in
[host-reboot.md](host-reboot.md). It is hardware-pending.

The virtio-fs read-only bit on a named cache is set in unit tests. A
booted macOS guest has not been used to confirm the guest cannot write
through that mount. That check is hardware-pending.

Host-side checks that Linux does run:

- `emptyDir.sizeLimit`: directory usage on the probe interval. Absolute
  and dangling symlinks do not fail the pod. A relative symlink that
  lexically leaves the directory fails it, and the message has no host path
- Projected ServiceAccount tokens: one token per projection, empty and
  failed mints refused, refresh rewrites the file before expiry

Tagged `//go:build darwin && arm64` and skipped under `-short` when a
helper detects missing entitlements:

| Test | Needs |
|---|---|
| VZ configuration validate | Virtualization.framework, codesigned test binary |
| clonefile overlay | APFS volume |
| vsock round-trip | a running macOS VM with the agent |
| IPSW restore | an IPSW, 30-60+ minutes, lots of disk |
| Bridged IP | vmnet entitlement, real L2 |
| Metal selftest | graphics device + guest agent |

`make test` runs unit tests including clonefile on Darwin. It does **not**
boot a VM.

## Memory budget, serial log, pod clone, VZ trace

These are covered in-process. They do not boot a `VZVirtualMachine`.

| What | Tests |
|---|---|
| Default reservation `12Gi`, slot cap `18Gi`, `12Gi + 2×18Gi` fits 48Gi and exceeds 32Gi | `TestDefaultMemoryBudgetFits48GiHost`, `TestMemoryBudgetRejectsWhenReservePlusTwoCapsExceedsRAM`, `TestSlotMemoryCapEnv`, `TestValidateUsesPhysicalMemoryReader` in `pkg/config` |
| Capacity stays physical RAM; allocatable on a 48Gi host is 36Gi. Empty guest request is 4Gi. A request above 18Gi is rejected | `TestCapacityReflectsTwelveGiReservation`, `TestAdmitGuestMemorySlotCap` in `pkg/node`. `TestAdmissionRejectsGuestMemoryAboveSlotCap` in `pkg/provider` rejects with `VMBudgetExceeded` before a VM starts |
| Per-file clone, symlink refusal, `ENOTSUP` with no full copy, partial directory removed. A directory source is refused by `refuseCloneSource` | `TestCloneOverlayClonesFilesIndividually`, `TestCloneOverlayRefusesSymlinkSource`, `TestCloneOverlayENOTSUPDoesNotCopy`, `TestCloneOverlayRemovesPartialPodDir` in `pkg/image` |
| `serial.log` mode 0600, rotation at 16 MiB, copy wait unblocks after the read end is closed | `TestSerialLogRotatesAndStaysPrivate`, `TestSerialCopyWritesGuestBytes`, `TestSerialCopyCloseUnblocksWhenWriteEndStaysOpen` in `pkg/runtime/vz` |
| Trace file mode 0600, exclusive create, token redacted, `ParseHWTrace` plus `CheckTransitions` on a scripted factory. A path that cannot be opened fails `Create` | `TestTraceRecorderMatchesHWSchema`, `TestNewOpensTraceAndCreateReportsOpenError` in `pkg/runtime/vz` |

`CheckTransitions` actions are `start`, `stop`, `pause`, `resume`, and
`save`. A `request_stop` transition is outside that set.
`ParseHWTrace` accepts `source: hardware` and does not read `mono_ns`.
The recorder stamps a strictly increasing `mono_ns`. Guest bytes in
`serial.log`, and a hardware trace whose callback order matches the
framework on that run, are the procedures in
[HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md) and
[hardware-gate.md](hardware-gate.md).

## End-to-end (self-hosted Mac)

Prerequisites: signed `darwin-node`, a baked image, a cluster, Docker for
sidecars.

```bash
# from the Mac that will be the node
make sign
./bin/darwin-node --nodename=e2e-mac --allow-nat-workloads

kubectl apply -f examples/pod.yaml
kubectl wait --for=condition=Ready pod/macos --timeout=15m
kubectl exec macos -c macos -- /usr/bin/uname -a
kubectl logs macos -c macos --tail=50
```

Hybrid:

```bash
kubectl apply -f examples/pod-hybrid.yaml
```

Documented failure: a third pod must become Failed `VMCapacityExhausted`.

## CI

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs on every push
and pull request. `workflow_dispatch` runs it by hand. `make test` is the
same `go test` line as the two test jobs.

| Check | Runner | What it runs |
|---|---|---|
| `test` | `macos-latest` | `go vet ./...`, `go test ./... -short -count=1 -race -timeout 600s`, license-file checks, `make dist` |
| `test (linux)` | `ubuntu-latest` | `go vet ./...`, `go test ./... -short -count=1 -race -timeout 600s` |
| `kubelet auth envtest` | `ubuntu-latest` | `make test-kubelet-auth` |
| `lint` | `ubuntu-latest` | golangci-lint v2.12.2 with [`.golangci.yml`](../.golangci.yml) |
| `govulncheck` | `ubuntu-latest` | govulncheck v1.7.0. Exit code 3 (findings reported) is printed and does not fail the job. The workflow message still describes that set as the Go 1.25 standard-library and dependency findings. The module requires Go 1.26.3 (`go 1.26.3` in `go.mod`). |
| `e2e (self-hosted)` | `[self-hosted, macOS, ARM64, darwin-node-e2e]` | `go test ./... -count=1 -timeout 120s`, including clonefile. Only on `workflow_dispatch`. No runner is attached, so the job does not run. |

Hosted macOS runners are themselves VMs and cannot boot a macOS guest, so
they never run the hardware gate. A hosted macOS job is sometimes cancelled
with "not acquired by runner" when GitHub has no free runner. Re-run it.
That cancellation is a missing runner, not a failed test. A green CI
job is not a hardware pass. The staged gate is `scripts/hw-gate.sh` on
a bare-metal Mac
([hardware-gate.md](hardware-gate.md),
[HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md)).

## Visual debug (no cluster)

```bash
./bin/darwin-node debug-dump -o /tmp/debug-snapshot.json
# writes /tmp/debug-snapshot.json and /tmp/snapshot.js
mkdir -p web && cp pkg/debug/assets/debug.html pkg/debug/assets/debug.js web/
open web/debug.html   # or open the copies written next to snapshot.js
```

Embed source of truth is `pkg/debug/assets/` (`go:embed`). Top-level `web/` is a
gitignored local convenience for `file://` browsing. The page uses plain
`<script src>` (not ES modules) so `file://` works.
