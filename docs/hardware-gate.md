# Hardware gate

The first Mac Mini bring-up is a staged fail-fast gate. It runs on the
Mac itself. It does not use a GitHub self-hosted runner. `scripts/hw-gate.sh`
is the entry point. Stage 0 is implemented. Stages 1–4 are Go skeletons
with the thresholds below as named constants. A skeleton skips unless
`DARWIN_NODE_HW_GATE_EXECUTE=1`, in which case it fails instead of
passing.

The numbers in `pkg/runtime/simvz/testdata/latency_example.jsonl` and
`pkg/vzcontract/testdata/vz_traces/hw/example_transition.jsonl` are
placeholders. They are not measurements. A real run writes its own JSONL
at the trace path this script prints, and that file is what a later
recalibration should load.

## How to run

On the Apple-silicon Mac, from a checkout:

```
make sign
cp bin/darwin-node bin/darwin-vm-supervisor
ulimit -n 65536
./scripts/hw-gate.sh --stage 0
```

`darwin-node` is one signed binary with two roles. The gate codesigns
both paths, so the supervisor path has to be a copy (or a hard link) of
the signed node, or `DARWIN_NODE_SUPERVISOR_BIN` has to point at one.
`DARWIN_NODE_BIN` overrides the node path. The default is `bin/` under
the repo root.

```
./scripts/hw-gate.sh                              # stage 0, then stop at stage 1
./scripts/hw-gate.sh --stage 1
./scripts/hw-gate.sh --stage all --trace /tmp/hw-gate.jsonl
```

The default trace is `.cache/hw-gate/trace.jsonl` (gitignored). Stage 0
appends one JSON object per check: `time`, `stage`, `check`, `ok`,
`detail`. That path is where a hardware run of a later stage should
append latency histograms and the vzcontract hardware schema
(`docs/simvz.md`, `pkg/vzcontract/testdata/vz_traces/hw/`).

Exit codes:

| Code | Meaning |
| --- | --- |
| 0 | Every requested stage passed. `--stage 0` can do this. |
| 1 | A stage failed. The script stops there. |
| 2 | The next stage is hardware-pending (the test skipped). Not a pass. |

A host that is not `darwin/arm64` exits 2 immediately.

The tagged tests are `//go:build darwin && hwgate`. `go test ./...` does
not build them, on Linux or on the macOS CI runner. The macOS CI job
typechecks them with `go vet -tags hwgate ./test/hwgate/`.

## Stage 0 — host pre-flight (30s)

All of these are checked. The stage fails if any one fails.

| Check | Pass |
| --- | --- |
| entitlement | `codesign -d --entitlements -` on `darwin-node` and `darwin-vm-supervisor` both show `com.apple.security.virtualization` |
| nofile | `ulimit -n` >= 65536 (`unlimited` counts) |
| socket | longest unix socket path <= 96 bytes |
| apfs | volume is APFS and container free space >= 250 GiB |
| sleep | `pmset -g` field `sleep` is 0 (not `disksleep` or `displaysleep`) |
| orphan | 0 `com.apple.Virtualization.VirtualMachine` processes and 0 `io.darwin-node.slot-` launchd jobs |
| slots | 2/2 slots free |

Socket paths scored are `<run>/slot-0.sock`, `<run>/slot-1.sock`, and
`$TMPDIR/darwin-console-01234567.sock`. The default run directory is
`~/Library/Application Support/io.darwin-node.node/run`. 96 bytes is
stricter than the macOS `sockaddr_un` limit. A long home directory fails
the check on purpose.

## Stage 1 — single-VM smoke

3 sequential cold-boot pods, 3/3 Succeeded with stdout and stderr.

| Metric | Bound |
| --- | --- |
| clonefile per file | p50 <= 15ms, p95 <= 50ms, max <= 200ms |
| Start to Running | p95 <= 3.0s |
| cold boot to Adopt+Ready | p50 <= 32s, p95 <= 45s, hard 75s |
| StopVM to XPC helper exit, pod dir unlink, and slot release | p95 <= 4.0s, max <= 10s |

`TestHW_ClonefileUnderDualSlotIO` is the clonefile measurement while
both slots have guest I/O. The 75s hard cold boot and the 10s stop max
fit inside the fuzzer's `vzcontract.PhaseDeadlines` (90s cold boot, 15s
StopVM).

## Stage 2 — real VZ under -race

About 20 lifecycles. 0 race warnings. 0 ObjC `SIGABRT`. A third
concurrent Start fails with `VZErrorVirtualMachineLimitExceeded`
(`VZErrorDomain` code 6) and does not perturb slots 0 and 1. Drain
within 5s: fds and goroutines at the baseline, pod directories 0.

`TestHW_VZContractWithRaceDetector` is the contract suite. The script
passes `-race` for this stage.

## Stage 3 — security

6 pods: 2 concurrent, then 4 sequential.

- Distinct `IOPlatformUUID` and serial on every pod.
- Mutating `aux.img` leaves the golden image and the next pod's hash unchanged.
- 0 entropy collisions across `/dev/random`, `getentropy`, `arc4random_buf`, and `SecRandomCopyBytes`.
- A bad reseed aborts admission within 1.0s and does not start a Workload.
- Read-only virtio-fs writes and symlink escapes fail with `EROFS` or `EACCES` (`TestHW_VirtioFSReadOnlyAndSymlinkEscape`).
- A 100 MiB oversize frame and 1000 vsock connect/half-close attempts leak 0 fds.
- The ephemeral keychain is the default.

## Stage 4A — 60 minutes

40 `restartPolicy: Never` pods across 2 slots.

| Action | Bound |
| --- | --- |
| 500× Adopt `SCM_RIGHTS` | net fd delta 0 |
| 10× `kill -9` darwin-node | re-adopt <= 2.0s, 0 duplicate Workload |
| 5× `kill -9` supervisor | detected p95 <= 500ms, max <= 2s, slot freed once |
| supervisor wedged with `SIGSTOP` | reclaimed <= 13s |

`TestHW_VsockHalfCloseAndGCRetention`,
`TestHW_NodeRestartVsHostRebootReconciliation`, and
`TestHW_DualSlotMemoryPressureUnderRace` (2 VMs at 18 GiB each) sit in
this stage. The script passes `-race`.

## Stage 4B — 24h soak

At least 1000 pods. After the run plus a 10s cooldown:

| Invariant | Bound |
| --- | --- |
| slots | 2/2 free |
| fds | baseline ± 0 |
| goroutines | baseline ± 0 |
| Mach ports | baseline ± 2 |
| orphan pod dirs, launchd jobs, VZ XPC processes | 0 |
| RSS drift across pods 10..40 | <= +15 MiB |
| unreclaimed APFS blocks | <= 16 MiB |

## Procedures this script does not run

`scripts/hw-gate.sh` does not boot a guest for the checks below. They
are hardware-pending. The same steps are in
[HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md). The Mac Mini reboot
checklist is in [host-reboot.md](host-reboot.md). Stale slot plist
removal in that checklist runs only when the process after reboot is
started with `--vm-supervisor=on`. The checked-in node plist does not
pass that flag. There is no 3-second timer in the process; three
seconds is the observation window. The in-process settlement finishes
in under one second.

### Guest bytes in serial.log

Needs a signed `darwin-node` and a restore image.

1. Boot one pod through the vz runtime so the disk is
   `<cache>/pods/<uid>/overlay/disk.img`.
2. While the guest is starting, or after a boot that hangs before the
   agent, read `<cache>/pods/<uid>/serial.log`.

Pass: mode 0600; non-empty firmware or kernel bytes within the boot
window; past 16 MiB (`16 << 20`), the previous bytes are in
`serial.log.1` (mode 0600) and the live file is at most 16 MiB; `Stop`
waits at most 2 seconds for the serial copy, then closes the host read
end and returns once that copy exits. A stop that stays inside the
copy after that wait fails.

Fail: the file stays empty while the guest is producing serial output,
the mode is not 0600, or `Stop` stays blocked in the serial copy after
the 2 second wait.

`--serial-console` is the interactive port. This log is attached on
every darwin/arm64 vz VM.

### Trace callback order and NSError catalog

Needs the same signed binary and a real guest.

1. Start `darwin-node` with `--vz-trace-out=<path>` (mode 0600,
   opened with `O_EXCL`).
2. Start a VM, then stop it. Also issue one refused call, such as
   `Stop` while the VM is already `Stopped`.
3. Parse the file with `vzcontract.ParseHWTrace`.

Pass: the file parses with `source: hardware`; `mono_ns` increases
(`ParseHWTrace` does not read that field; the recorder's `stamp` writes
it); the agent token is absent; a successful start has `post_state`
`Running`; the refused call is a `rejected` line with `nserror_domain`
`VZErrorDomain`, `nserror_code` 3, and `name`
`VZErrorInvalidVirtualMachineState` when that is the error the
framework returned; the recorded `state_change` / `completion_handler`
order matches the framework on that run. The recorder appends
`completion_handler` after the `state_change` notifications it drained
and does not set `order`. A completion-before-KVO framework order
disagrees with this file and fails.

Fail: parse error, missing `completion_handler`, secret material, mode
other than 0600, or the recorded order disagrees with the framework
callbacks from the same run.

`request_stop` lines are best-effort. They are not in the
`CheckTransitions` action set. That helper's actions are `start`,
`stop`, `pause`, `resume`, and `save`.

## What CI proves

CI proves the parsers, the threshold constants, the script's refusal on
a non-arm64 host, and that the darwin skeletons typecheck. It does not
boot a VM. A green CI job is not a hardware pass.
