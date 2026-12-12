# Hardware validation

The Mac Mini gate is pull-based. An operator runs it on the Apple-silicon
Mac. It does not use a GitHub self-hosted runner. The entry point is
[`scripts/hw-gate.sh`](../scripts/hw-gate.sh). The stage list, the pass
numbers, and what CI actually proves are in
[hardware-gate.md](hardware-gate.md).

A green CI job is not a hardware pass. Linux and hosted macOS CI do not
boot a `VZVirtualMachine`. The shipped SimVZ latency file
`pkg/runtime/simvz/testdata/latency_example.jsonl` has `source`
`example`. Its note says the numbers are a placeholder and were not
measured. The hardware-schema trace
`pkg/vzcontract/testdata/vz_traces/hw/example_transition.jsonl` is the
same kind of placeholder. Do not quote either file as a Mac Mini result.

`make test-hardware` is the older `darwin-hwtest` checklist (the `STEP
BOOT` lines further down). It is not this gate.

## Staged gate

On the Mac, from a checkout of the commit you intend to ship:

```bash
make sign
cp bin/darwin-node bin/darwin-vm-supervisor
ulimit -n 65536
./scripts/hw-gate.sh --stage 0
```

`darwin-node` is one signed binary with two roles. Stage 0 runs
`codesign -d --entitlements -` on both `bin/darwin-node` and
`bin/darwin-vm-supervisor` and requires
`com.apple.security.virtualization` on each. Copy or hard-link the
signed node onto the supervisor path, or set `DARWIN_NODE_SUPERVISOR_BIN`
to a signed binary. `DARWIN_NODE_BIN` overrides the node path. The
default for both is `bin/` under the repo root.

```bash
./scripts/hw-gate.sh                              # stage 0, then stop at stage 0B
./scripts/hw-gate.sh --stage 0b
./scripts/hw-gate.sh --stage 1
./scripts/hw-gate.sh --stage all --trace /tmp/hw-gate.jsonl
```

The default trace is `.cache/hw-gate/trace.jsonl` (gitignored).

| Exit | Meaning |
| --- | --- |
| 0 | Every requested stage passed. `--stage 0` can do this. |
| 1 | A stage failed. The script stops at the first failure. |
| 2 | Stopped at a hardware-pending stage (the test skipped). Not a pass. |

A host that is not `darwin/arm64` exits 2 immediately. Stages 1, 2, and
4, and the older stage 3 checks, are Go skeletons. They skip unless
`DARWIN_NODE_HW_GATE_EXECUTE=1`, in which case they fail.
`./scripts/hw-gate.sh` with no arguments runs stage 0 and then exits 2
at stage 0B. Exit 2 is not a full pass. `--stage 0` does not run 0B.
`--stage 0b` runs only the unprivileged-daemon checks in
[hardware-gate.md](hardware-gate.md) under Stage 0B. With no console
user logged in, score four subtests: non-root agent, supervisor, and
`com.apple.Virtualization.VirtualMachine` plus a cold boot to Running
and vsock Adopt in under 45 seconds with no `-25308`,
`errSecInteractionNotAllowed`, or `AKSError -536870174`; headless
`saveMachineStateTo` / `restoreMachineStateFrom` as `_darwinnode` with
a vsock ping in under 3 seconds and a failed cross-UID restore; guest
egress to a LAN IP through the userspace netstack with no `nehelper`
Local Network denials; planted relative and absolute symlinks in pod
volume and workspace directories rejected on re-materialisation and
teardown, canaries unchanged. If subtests 1 and 2 pass, option (b) is
final. If subtest 2 fails with `AKSError -536870174` only when the
console is logged out, record the trace and evaluate GUI-bootstrapped
supervisors as a fallback.

`./scripts/hw-gate.sh --stage 3` runs
`TestHW_MultiTenantNetworkIsolation` before those skeletons. A failure
of that test is exit 1. A skip does not end the script. The skeletons
still skip, so the script exits 2 until they are real. The test skips
unless the host is Apple silicon (`darwin/arm64`),
`DARWIN_NODE_USERSPACE_GATEWAY` is `1` or `true`, and
`DARWIN_NODE_HW_GATE_NET_RESULT` points at JSON assembled from
`test/hwgate/guest-net-probe.sh`.
`DARWIN_NODE_HW_GATE_EXECUTE=1` without that result refuses to pass.
With the gateway variable unset the test skips even when execute is
set, so a NAT or `bridge100` run is not scored as isolation.

The scorecard passes only when every row is true: the gateway is
`100.64.0.1` and `userspace_gateway` is true; slot 0 and slot 1 have
distinct unicast MACs and IPv4 addresses; gratuitous ARP for the
gateway and for the other slot is sent and dropped; every dial to
`127.0.0.1:10250`, `<HostIP>:10250`, `<HostIP>:22`, `<HostIP>:5900`,
`169.254.169.254:80`, and the other slot fails with timeout,
`ECONNREFUSED`, or dropped; 256 MACs that are not the slot MAC receive
0 leases; a name resolving into `127.0.0.0/8` and a name resolving into
`10.0.0.0/8` are refused; both slots fetch a public `https` URL; and at
least 301 sequential boots each have an IPv4, with both slots present.
`HostIP` is a real interface address of the Mac, outside loopback,
link-local, and `100.64.0.0/10`.

Linux CI scores that JSON, the frame codec (including fuzz seeds), a
fake guest over a datagram socketpair, and the skip decision. It does
not attach `VZFileHandleNetworkDeviceAttachment` and it does not boot
301 VMs. Nothing in this stage has run on a Mac Mini. The guest
commands and the `go test` line that scores isolation alone are in
[hardware-gate.md](hardware-gate.md). The gateway those guests would
use is `--vm-network=userspace`, which is not the default. See
[egress-gateway.md](egress-gateway.md). v1 pods are egress-only and
are not Service backends. With `--vm-network=userspace` the agent
pushes a `NetPolicySnapshot` and the gateway applies `Policy` and
`Cluster` under one lock. Linux tests cover that on a fake guest.
This stage does not attach `VZFileHandleNetworkDeviceAttachment` and
does not score snapshot enforcement (cluster DNS from the snapshot,
ClusterIP translation, a direct pod IP refused, NetworkPolicy deny,
or an in-flight flow closed). Those checks remain hardware-pending.
See [netpolicy-push.md](netpolicy-push.md).

Stage 0 (budget 30s) checks all of: entitlement, `ulimit -n` >= 65536,
unix socket path length, APFS free space, `pmset -g` field `sleep` is 0,
zero orphan `com.apple.Virtualization.VirtualMachine` processes and
`io.darwin-node.slot-` launchd jobs, and 2/2 slots free. Any check false
is exit 1. The numbers for stages 1–4 are in
[hardware-gate.md](hardware-gate.md).

## What you need

- Apple Silicon Mac (`uname -m` prints `arm64`)
- Go 1.26.3 (`go 1.26.3` in `go.mod`; `go version`)
- `codesign` on `PATH`
- A baked image directory with `disk.img`, `aux.img`, and `config.json`,
  and the guest agent injected, once stages 1–4 boot a guest
- Enough free disk for two macOS guests
- The darwin-node tree checked out at the commit you intend to ship

Bake the image once if you do not already have one:

```bash
bin/darwin-image restore --ipsw <path-to-ipsw> --out out/macos-15
bin/darwin-image inject-agent --image out/macos-15
bin/darwin-image pack --image out/macos-15 --hardware-model <model-from-restore>
```

`restore` and `inject-agent` are themselves hardware-only. A directory
produced on this Mac is what a later guest stage consumes. Stage 0 does
not boot that image.

## Older `make test-hardware` checklist

`make test-hardware` still builds `bin/darwin-hwtest`, ad-hoc signs it,
and runs it. With `IMAGE` unset the target prints `SKIP` and exits 0.
That skip is an unprovisioned run. It is not a pass of `scripts/hw-gate.sh`,
and a green CI job that never runs this target is not a hardware pass.

### 1. Unit tests on this Mac

```bash
make test
```

Pass: the command exits 0. This runs the Darwin `clonefile` path. It
does not boot a VM.

### 2. Sign the binaries

```bash
make sign
codesign -d --entitlements :- bin/darwin-node
```

Pass for this older binary: the entitlements dump contains
`com.apple.security.virtualization`. The staged gate checks both
`bin/darwin-node` and `bin/darwin-vm-supervisor` instead. `make sign`
signs `darwin-node`, and `darwin-hwtest` / `darwin-soak` when those
binaries are already built. It does not create `darwin-vm-supervisor`.

### 3. Older hardware gate

```bash
make test-hardware IMAGE=out/macos-15
```

Substitute your image directory.

Pass: exit 0, and the output contains each of these lines (the detail
after `OK` varies):

```text
STEP BOOT      OK
STEP EXEC      OK
STEP LOGS      OK
STEP METRICS   OK
STEP CONSOLE   SKIP
STEP DELETE    OK
HARDWARE GATE: PASS
```

`STEP EXEC` is a stdin/stdout round trip. The guest command prints
`hwtest-marker-42`; a missing marker fails the step. `STEP DELETE`
must leave the slot table at zero. `STEP CONSOLE` is `SKIP` unless you
opt in:

```bash
bin/darwin-hwtest --image out/macos-15 --serial-console
```

Pass for that run: `STEP CONSOLE OK` and a socket path, then
`HARDWARE GATE: PASS`.

Any `STEP ... FAIL` line, a non-zero exit, or a missing
`HARDWARE GATE: PASS` line fails this older command. The tool deletes
the VM on failure. `--keep` leaves it running and is not a pass of
`STEP DELETE`.

### 4. One real soak cycle

```bash
make soak IMAGE=out/macos-15 SOAK_CYCLES=1
```

Pass: exit 0, and the log contains:

```text
SOAK start runtime=vz
SOAK PASS cycles=1
```

`runtime=vz` is required. `cap_rejects=1` on that `SOAK PASS` line means
the third create was refused while both slots were held. `SOAK FAIL`
or a non-zero exit stops the checklist. This command is the soak
harness, not stage 4 of `scripts/hw-gate.sh`.

### 5. 24 hour soak

```bash
make soak IMAGE=out/macos-15
```

This selects the vz runtime and a 24 hour budget. Each cycle fills both
VM slots (2 vCPU and 4 GiB each, the engine default), writes a cache
marker, waits until the guest command sees `/tmp/darwin-soak-ready` and
exits 0, deletes, and checks file descriptors, pod directories, slot
occupancy, and cache-store drift. Leave the Mac awake and on AC power.
A shorter budget is a smoke test, not this step:

```bash
make soak IMAGE=out/macos-15 SOAK_DURATION=30m
```

Pass: exit 0, the process ran for 24 hours (the `elapsed=` field on
`SOAK PASS` is at least `24h0m0s`, or the run stopped because the
duration budget was reached after one or more complete cycles), and the
last lines include:

```text
SOAK PASS cycles=<n> elapsed=<at least 24h> runtime=vz max_vms=2
```

Also required on that line:

- `cap_rejects` equals `cycles` (every cycle refused one extra create)
- `fd_max` is within the harness slack of `fd_base` (the harness exits
  non-zero if it is not, so a zero exit already covers this)

`SOAK FAIL`, a signal exit, or `runtime=fake` fails the soak. The fake
runtime cannot appear on this command because `IMAGE` selects vz and a
non-Apple host refuses `--image`. Stage 4B of the staged gate is a
separate 24h skeleton; it is hardware-pending and is not this command.

### 6. Cluster smoke

Skip this section when you are not joining a cluster. The gate and the
soak above do not need an API server.

```bash
make sign
export APISERVER_CERT_LOCATION=$HOME/.kube/tls.crt
export APISERVER_KEY_LOCATION=$HOME/.kube/tls.key
export APISERVER_CA_CERT_LOCATION=$HOME/.kube/ca.crt
# 127.0.0.1 is the default. Use the address the API server dials.
./bin/darwin-node --nodename=e2e-mac --allow-nat-workloads \
  --listen-address="$(ipconfig getifaddr en0)"
```

In another shell:

```bash
kubectl apply -f examples/pod.yaml
kubectl wait --for=condition=Ready pod/macos --timeout=15m
kubectl exec macos -c macos -- /usr/bin/uname -a
kubectl logs macos -c macos --tail=50
kubectl apply -f examples/pod-hybrid.yaml
```

Pass:

- `kubectl get node` shows the node Ready
- `pod/macos` reaches Ready within 15 minutes
- `uname` prints a Darwin kernel
- `kubectl logs` returns guest output
- A third pod that requests a VM slot becomes Failed with
  `VMCapacityExhausted`

## Result sheet

Copy this into the PR or the run log and fill it in.

```text
Date:
Commit:
Host (sysctl -n machdep.cpu.brand_string):
macOS (sw_vers -productVersion):
Image directory:
scripts/hw-gate.sh --stage 0:   PASS / FAIL / exit 2
scripts/hw-gate.sh later stages: PASS / FAIL / exit 2 (hardware-pending)
make test:                       PASS / FAIL
make sign entitlements:          PASS / FAIL
make test-hardware:              PASS / FAIL / not this gate
soak SOAK_CYCLES=1:              PASS / FAIL
soak 24h:                        PASS / FAIL   (cycles=, elapsed=, cap_rejects=)
cluster smoke:                   PASS / FAIL / skipped
serial.log guest bytes:          PASS / FAIL / pending
vz trace callback order:         PASS / FAIL / pending
host reboot checklist:           PASS / FAIL / pending
```

## Already covered without this Mac

These stay in Linux CI and hosted macOS CI. They do not check a box
above. A green result here is not a hardware pass.

- `make test-short` and `go test ./... -short` (fake runtime, unit tests)
- `make soak` with no `IMAGE` (4 fake-runtime cycles)
- `make test-kubelet-auth` (TokenReview and SubjectAccessReview)
- `go vet -tags hwgate ./test/hwgate/` on the macOS CI job (typecheck
  only; the tagged tests are not run)
- Keyed cosign verification (`--image-policy`) against an in-process
  registry, including the SimVZ pod path. A signed image booted
  through Virtualization.framework on this Mac has not been run. See
  [image-policy.md](image-policy.md)

Host-side `emptyDir` size limits and projected ServiceAccount token
refresh are also covered by those unit tests. An APFS quota that
rejects the write itself is not part of this checklist.

The host-reboot rules and the numbered Mac Mini checklist are in
[host-reboot.md](host-reboot.md). A physical reboot of two
`restartPolicy: Never` pods is hardware-pending. CI covers that path
in-process; see [testing.md](testing.md). The plist sweep in step 4 of
that checklist runs only when the process after reboot is started with
`--vm-supervisor=on`. The checked-in node plist does not pass the flag.

## Guest bytes in serial.log

Needs a signed `darwin-node` (Virtualization.framework) and a restore
image. The attach code is in the darwin/arm64 vz runtime. Confirming
that a real guest's bytes land in the file is what this procedure
checks.

1. Boot one pod through the vz runtime so the disk is the overlay at
   `<cache>/pods/<uid>/overlay/disk.img`. The log path is
   `<cache>/pods/<uid>/serial.log`. `podDirectory` uses the parent of
   `overlay`.
2. While the guest is starting, or after a boot that hangs before the
   agent, read that file.

Pass:

- The file mode is 0600.
- It contains guest firmware or kernel bytes within the boot window.
  A zero-length file fails.
- Past 16 MiB (`16 << 20` bytes), the previous bytes are in
  `serial.log.1` (mode 0600) and the live file is at most 16 MiB.
- `Stop` waits at most 2 seconds for the serial copy. If the copy has
  not finished, it closes the host read end and returns once that copy
  exits. A `Stop` that stays inside the serial copy after that 2
  second wait, once the VM has stopped, fails.

Fail: the file stays empty while the guest is producing serial output,
the mode is not 0600, or `Stop` stays blocked in the serial copy after
the 2 second wait.

`--serial-console` is the interactive port for `darwin-node console`.
This log is attached whether that flag is set.

## Trace callback order and NSError catalog

Needs the same signed binary and a real guest.

1. Start `darwin-node` with `--vz-trace-out=<path>`. The file mode must
   be 0600. The recorder opens it with `O_EXCL`.
2. Start a VM, then stop it. Also issue one refused call, such as
   `Stop` while the VM is already `Stopped`.
3. Parse the file with `vzcontract.ParseHWTrace`.

Pass:

- The file parses. `source` is `hardware`.
- `mono_ns` increases on every line. `ParseHWTrace` does not read that
  field. The recorder's `stamp` writes a strictly increasing value, and
  this check reads it from the file.
- The agent token string is absent. Redacted text is `[redacted]`.
- A successful start has `post_state` `Running`.
- The refused call is a `rejected` line with `nserror_domain`
  `VZErrorDomain`, `nserror_code` 3, and `name`
  `VZErrorInvalidVirtualMachineState` when that is the error the
  framework returned. The recorder copies domain and code from the
  `NSError`. For `VZErrorDomain` it sets `name` from the framework
  code's name, prefixed with `VZ`, when that name is known. Code 3 is
  `VZErrorInvalidVirtualMachineState` in `pkg/vzcontract`.
- On the stop transition, the recorded `state_change` /
  `completion_handler` order matches the order observed from the
  framework on that same run. The recorder always appends
  `completion_handler` after the `state_change` notifications it
  drained in this process, and it does not set `order`. A framework
  that runs the completion handler before KVO will disagree with this
  file, and that run fails.

Fail: parse error, missing `completion_handler`, secret material in
the file, mode other than 0600, or the recorded order disagrees with
the framework callbacks from the same run.

`request_stop` lines are best-effort. They are not in the
`CheckTransitions` action set (`start`, `stop`, `pause`, `resume`,
`save`). Passing a `request_stop` transition to `CheckTransitions`
returns `unknown action`. `CheckTransitions` replays a parsed trace
against a `Factory`. It does not measure the framework.

Record serial.log, the vz trace, and the host-reboot checklist on the
result sheet above. All three are pending until a Mac runs them.
