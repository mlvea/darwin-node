# Installation

## Requirements

- Apple Silicon Mac (arm64). Host macOS **13** or newer, and a guest
  image of macOS **13** or newer. The README Requirements section names
  the Virtualization.framework APIs that set that floor.
- A Kubernetes cluster (the Mac joins as a node).
- A macOS VM image in Darwin-Node (or Agoda-compatible) OCI format, **or**
  an IPSW to bake one with `darwin-image`.
- For sidecars: a Docker daemon (Colima, Docker Desktop, or equivalent).
- Codesigning: ad-hoc is enough for NAT. Bridged networking needs Apple-approved
  `com.apple.vm.networking`.
- Go **1.26.3** (`go 1.26.3` in `go.mod`). The userspace egress gateway
  imports gVisor, and this module builds with that Go version. CI uses
  `go-version-file: go.mod`.

## Build

```bash
make build
make sign          # ad-hoc sign with Virtualization entitlement
```

`make sign` is an ad-hoc signature. It is enough to boot a VM on the
Mac that built it. A binary other people run needs a Developer ID
Application signature and notarization. That is a release step, not a
CI secret: sign with the Developer ID certificate, staple the
notarization ticket, and only then point the Homebrew formula at the
archive. This repository does not store the certificate or the
notary key. The formula in `deploy/homebrew/darwin-node.rb` stays a
sketch until those notarized archives exist.

Binaries land in `./bin/`:

- `darwin-node`, host agent
- `darwin-guest-agent`, injected into images
- `darwin-image`, bake / pack / pull / verify
- `darwin-hwtest`, hardware release gate
- `darwin-soak`, adopt/delete soak harness

To stage a redistributable directory (binaries plus `LICENSE`,
`NOTICE`, and `THIRD_PARTY_NOTICES`):

```bash
make dist          # writes ./dist/
```

Do not publish `bin/` or a GitHub release tarball of binaries without
those three files. MIT and BSD-3-Clause dependencies (Code-Hex/vz,
gopsutil, golang.org/x) require their copyright notices in the
distribution. `make licenses` regenerates `THIRD_PARTY_NOTICES` from
the Go module graph after dependency changes.

## Run (dev)

Cluster mode refuses a plaintext kubelet HTTP server and refuses to start
without a client CA. The kubeconfig user should be `system:node:<nodename>`
in group `system:nodes` (see [security notes](security.md)). The listen
address defaults to `127.0.0.1`. Set it to the address the API server
dials before expecting `kubectl logs` or `kubectl exec`.

```bash
export KUBECONFIG="$HOME/.kube/config"
export APISERVER_CERT_LOCATION="$HOME/.kube/tls.crt"
export APISERVER_KEY_LOCATION="$HOME/.kube/tls.key"
export APISERVER_CA_CERT_LOCATION="$HOME/.kube/ca.crt"

./bin/darwin-node \
  --nodename="$(hostname | tr '[:upper:]' '[:lower:]')" \
  --listen-address="$(ipconfig getifaddr en0)" \
  --allow-nat-workloads \
  --log-level=info
```

Without a cluster, `--runtime=fake --standalone` still prints capacity
(`pods=2`, `vm=2`) and needs no certs. Certificate rotation cannot be
combined with `--standalone`.

## Node certificates (opt-in)

`--rotate-server-certificates` and `--rotate-client-certificates`
default to off. With both off, darwin-node loads `--kubeconfig` once
and the kubelet serving files still reload when their mtime or size
changes. That path is [kubeconfig-rotation.md](kubeconfig-rotation.md).

To bootstrap the node client certificate and request a kubelet serving
certificate, apply the CSR bindings and point the flags at files on
the Mac:

```bash
kubectl apply -f deploy/csr/clusterrolebindings.yaml
# or: helm upgrade --install darwin-node-csr deploy/csr/chart

./bin/darwin-node \
  --nodename="$(hostname | tr '[:upper:]' '[:lower:]')" \
  --listen-address="$(ipconfig getifaddr en0)" \
  --rotate-client-certificates \
  --rotate-server-certificates \
  --bootstrap-kubeconfig="$HOME/.kube/bootstrap-kubeconfig" \
  --cert-dir="$HOME/Library/Application Support/io.darwin-node.node/pki"
```

`--bootstrap-kubeconfig` (`DARWIN_NODE_BOOTSTRAP_KUBECONFIG`) is the
kubeconfig used to create the first client CSR. It should be a
short-lived bootstrap identity in `system:bootstrappers`, not a
cluster-admin kubeconfig. `--cert-dir` (`DARWIN_NODE_CERT_DIR`)
defaults to that Application Support `pki` path and is created only
when a rotation flag is on. The directory is mode `0700`. Private keys
are mode `0600`.

darwin-node does not approve CertificateSigningRequests. An approver
outside this process has to approve the first client CSR (signer
`kubernetes.io/kube-apiserver-client-kubelet`) and the serving CSR
(signer `kubernetes.io/kubelet-serving`). Join waits until the client
certificate is signed, so a missing approver hangs startup instead of
registering the bootstrap identity. Startup does not wait for the
serving certificate. Handshakes fail until it exists.

`deploy/csr/clusterrolebindings.yaml` binds
`system:certificates.k8s.io:certificatesigningrequests:nodeclient` to
`system:bootstrappers` and `selfnodeclient` to `system:nodes`.
`deploy/csr/chart` is the same bindings. Neither grants an approve
verb, and neither grants `create` on signer
`kubernetes.io/kubelet-serving`. The node identity needs that create
permission from somewhere else, or the serving CSR is never submitted.
After the node object exists, kube-controller-manager can approve a
renewal whose user is `system:node:<nodename>`.

Client rotation requires `--bootstrap-kubeconfig`. Either rotation flag
requires a cert directory. Either flag with `--standalone` is rejected.
The static serving files are not required while
`--rotate-server-certificates` is on. The client CA is still required.
See [node-certificates.md](node-certificates.md).

You should then see:

```bash
kubectl get nodes
# NAME             STATUS   OS-IMAGE          KERNEL-VERSION   CONTAINER-RUNTIME
# madushan-mac     Ready    macOS 15.x        Darwin 24.x      vz://15.x
```

Capacity must show `pods: 2`, `darwin.node/vm-slot: 2`, and `darwin.node/vm: 2`.
`darwin.node/vm-slot` is what macOS pods should request. See
[scheduling](scheduling.md).

## launchd (production)

```bash
sudo mkdir -p /var/log/darwin-node /etc/newsyslog.d
sudo cp deploy/launchd/io.darwin-node.node.plist /Library/LaunchDaemons/
sudo cp deploy/launchd/darwin-node.conf /etc/newsyslog.d/darwin-node.conf
# edit paths and environment
sudo launchctl load /Library/LaunchDaemons/io.darwin-node.node.plist
```

The plist writes stdout and stderr to `/var/log/darwin-node/stdout.log` and
`stderr.log`. `darwin-node.conf` is a newsyslog rule for those two files:
rotate at 1024 KB, keep 5 bzip2 archives, owner `root:admin`, mode `640`.
The `N` flag tells newsyslog not to signal syslogd. `newsyslog` runs on
its own schedule. launchd keeps the log descriptors open, so bytes written
after a rotation stay in the renamed file until the job starts again.

The plist passes `--nodename`, `--log-level`, and `--listen-address`.
Those flags win over the matching environment variables. Change the
listen address by editing `--listen-address`. Log level has no
environment variable. Image signature enforcement is off until you add
`--image-policy` to `ProgramArguments`, or
`DARWIN_NODE_IMAGE_POLICY` under `EnvironmentVariables`. The variable
is inherited by a slot supervisor, which then refuses to start when
the file cannot be loaded. The supervisor's own arguments do not
include the flag. The policy file, key files, and the two pod failure
reasons are in [image-policy.md](image-policy.md). Diagnosis is in
[Troubleshooting](image-policy.md#troubleshooting).

The guest-side plist is installed *inside images* by `darwin-image inject-agent`.
That job does not set `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM`. That variable
is for the SimVZ test child, not a VM image. It selects the in-memory
Adopt and keychain platforms. See
[Guest Adopt](#guest-adopt).

## Guest Adopt

Every pod start sends `Adopt` after the guest agent dials and before
volumes are placed or the workload starts, then installs a per-job
keychain, then starts the workload. An image whose guest agent
predates Adopt or `EphemeralKeychain` fails every pod until the image
is rebuilt. `DARWIN_NODE_ALLOW_LEGACY_GUEST=1` or `true` skips only a
missing `adopt` or `ephemeral-keychain` capability, or an
`unknown_method` response, and logs a warning. Default off. A bad proof
still fails the pod. A failed keychain create, unlock, default, search
list, or hide still fails the pod. The variable is read by the engine.
It is not a flag and it is not a field of `pkg/config.Config`. Detail:
[guest-adopt.md](guest-adopt.md) and
[guest-keychain.md](guest-keychain.md).

## Per-VM supervisor

The mode stays off unless the process is started with `--vm-supervisor=on`.
Off keeps each `VZVirtualMachine` inside the agent. On runs each VM in a
second process of the same signed binary. The protocol, threat model, and
upgrade flow are in [vm-supervisor.md](vm-supervisor.md). A wire-major
mismatch, a pre-handshake supervisor, or a protocol-major rejection does
not stop the VM; see
[vm-supervisor-versioning.md](vm-supervisor-versioning.md). Flags and
environment variables are in
[Per-VM supervisor configuration](#per-vm-supervisor-configuration).

| Role | How it starts | What it does |
|---|---|---|
| agent | `--role=agent` (default) | Virtual kubelet: image pull, pod watch, `:10250` |
| supervisor | `--role=supervisor --slot=0` or `--slot=1` | One VM and one control socket. It does not pull images, watch the API server, or listen on `:10250` |

`--slot` defaults to `-1` (unset). A supervisor process requires `0` or `1`.

### launchd slot plists

Do not install `deploy/launchd/io.darwin-node.slot-0.plist` or
`io.darwin-node.slot-1.plist`. They are the historical persistent form:
`RunAtLoad` true, `KeepAlive` `{SuccessfulExit=false}`, and run directory
`/var/lib/darwin-node/run`. The checked-in text is what
`cmd/darwin-node/supervisor_plist_test.go` pins. It is not the job the
agent submits.

`--vm-supervisor-spawn=launchd` writes a transient job at
`/var/run/darwin-node/io.darwin-node.slot-N.plist` (mode 0600).
`KeepAlive` is false. There is no `RunAtLoad` key. Create
`/var/run/darwin-node` mode 0700, owned by the GUI user, before using
that spawn mode. launchd does not create the directory. `/var/run` is
wiped on reboot, so launchd does not reload the job.

When the process starts with `--vm-supervisor=on`, it deletes installed
copies of `io.darwin-node.slot-0.plist` and `io.darwin-node.slot-1.plist`
from `~/Library/LaunchAgents`, `/Library/LaunchAgents`, and
`/Library/LaunchDaemons`, and bootouts those labels in the GUI domain
(`gui/$UID`) and the system domain. `deploy/launchd/io.darwin-node.node.plist`
is unchanged: it is not deleted and it is not booted out. Its `RunAtLoad`
and `KeepAlive` stay as checked in. Until that process starts, an
already-installed persistent slot job can still respawn a supervisor
with no VM. A start that leaves `--vm-supervisor` off does not run this
sweep.

Default spawn remains `subprocess`. That path starts the slot with
`Setsid` and does not ask launchd.

The socket and the boot lease stay in the run directory, which is
`--vm-supervisor-run-dir` (or
`~/Library/Application Support/io.darwin-node.node/run` when the flag is
on and the directory is left unset). Create that directory mode 0700,
owned by the GUI user, before the first boot. The transient plist has
no `Sockets` key. The process binds `<run dir>/slot-N.sock` itself. The
boot lease is `<run dir>/slots/slot-N/lease.json` (mode `0600`).
`/var/lib/darwin-node/run` is only the run directory named by the
historical slot plists. See [host-reboot.md](host-reboot.md).

`--vm-supervisor` stays default off until a Mac Mini passes the checks in
[vm-supervisor-hardening.md](vm-supervisor-hardening.md): file-descriptor
flatness across 500 adopts, `processType = Interactive` with no App Nap
on the VM host process, and `launchctl kickstart -k` leaving the
supervisor pid and `<run dir>/slot-N.sock` alive. The node plist sets
`AbandonProcessGroup` true and `ProcessType` `Interactive` for those last
two. CI checks that plist text. It does not boot launchd or a VM.

Lease JSON includes `host_boot_id` and `supervisor_proc_start`. A lease
written before those fields existed fails closed on re-adopt: the pid in
the lease is not signalled, and recovery asks a supervisor that is still
listening to `StopVM` and deletes the lease. The VM boot UUID (`boot_id`)
and the socket hello/ready handshake are unchanged.

Stop waits add a hang cap to the pod's termination grace. The supervisor
waits grace plus 10s and then exits 1. The node-agent waits grace plus
12s, sends `SIGKILL`, and waits for the process to exit. A supervisor
this agent spawns (`--vm-supervisor-spawn=subprocess`, the default) uses
stdin `/dev/null` and appends stdout and stderr to
`<run dir>/slot-N.supervisor.log` (mode 0600). The slot LaunchAgent logs
under `/var/log/darwin-node/` are unchanged.

Real LaunchAgent install, `launchctl kickstart`, codesign of the running
binary, and Virtualization.framework behaviour are hardware-pending. CI
checks the plist text. It does not boot launchd or a VM. The pending
framework paths are a file-handle NIC that actually moves frames (with
`--vm-network` left at `nat`, the agent does not bridge those frames
to host NAT; `--vm-network=userspace` is the opt-in gateway and has
not been run on a Mac Mini, see [egress-gateway.md](egress-gateway.md)),
`VirtioSocketDevice.Connect` on the Virtualization queue (today's guest
dials the host, so `Connect` completes when the guest listens), and
`Pause` plus `SaveMachineStateToPath` (the save API is macOS 14; on
macOS 13 the framework returns an error, and the minimum stays macOS 13).

### Socket path limit

macOS `sockaddr_un.sun_path` holds 103 bytes plus a trailing NUL. Linux
holds 107. The path that has to fit is `<run dir>/slot-N.sock`, not the
run directory alone. `Serve` rejects a longer path before it creates the
directory, and the error reports the length and the OS limit.

`/var/lib/darwin-node/run/slot-0.sock` is 36 bytes. The default
`$HOME/Library/Application Support/io.darwin-node.node/run/slot-0.sock`
fits when `$HOME` is at most 39 bytes: `/Users/` plus an account name of
32 characters is exactly 103, and one byte more is rejected. A longer
home directory needs a shorter `--vm-supervisor-run-dir` (or
`DARWIN_NODE_VM_SUPERVISOR_RUN_DIR`).

### Slot logs

The slot plists write:

- `/var/log/darwin-node/slot-0.stdout.log` and `slot-0.stderr.log`
- `/var/log/darwin-node/slot-1.stdout.log` and `slot-1.stderr.log`

`deploy/launchd/darwin-node.conf` rotates the node agent's
`/var/log/darwin-node/stdout.log` and `stderr.log` only. The four slot
paths are absent from that file, so newsyslog does not bound them.
`cmd/darwin-node/launchd_plist_test.go` requires the rule count in
`darwin-node.conf` to equal the node plist's two log files, so slot
rules stay out of that file. Add a separate newsyslog configuration when
those slot logs should rotate.

### Current limits of the flag

The first bullet is what startup does with the flag on. The lease does
not store the guest-agent token; the engine reads the kept
`control/agent-token` before the redial. The other bullets are still
open. [vm-supervisor.md](vm-supervisor.md) records the same open items.

- The supervised adapter adopts on first attach and on `Recover`
  through `supervisor.Adopt` (a fresh Connect over `SCM_RIGHTS`).
  With `--vm-supervisor` on, engine startup calls that `Recover`
  before it deletes unheld pod directories. A live supervisor whose
  lease matches `cache/pods/<uid>` is reattached as `Running`: the
  slot stays held, the disk and `control/agent-token` stay, the guest
  is redialed through the adopted fd, and no new VM is booted. The
  restart count and `status.startTime` (when set) are kept. Init is not
  applied again. The workload is sent once when an equal-major re-adopt
  says it has not started. Sidecars are created again. A
  dead supervisor on this boot keeps the node-restart settlement
  (`Never` stays `Failed` / `NodeRestarted`, slot free, disk removed;
  `Always`, `OnFailure`, and an empty policy receive one restart
  credit). A proved host reboot settles `Never` as `HostRebooted`
  without dialing and without waiting on the dead-man; the slot is not
  acquired. `Always` and `OnFailure` keep that one-restart credit and
  boot again. A ledger with no boot identity stays on `NodeRestarted`.
  See [host-reboot.md](host-reboot.md). A
  supervisor with no matching pod directory is stopped and its slot is
  released. Startup
  still deletes pod directories whose slots are not held. Supervisor
  death while the pod is `Running` is reason and message
  `supervisor lost` within about 2 seconds, with no replacement boot,
  and the slot is released once. The watch does not wait for the
  dead-man switch. Any other unexpected stop is still
  `macOS VM Failed unexpectedly`. The flag stays default off. With it
  off, `Recover` returns no machines. The started-ledger classification
  still runs, so a recorded host reboot still settles `Never` as
  `HostRebooted`. `Connect` during `Start` on real
  Virtualization.framework is hardware-pending. See
  [vm-supervisor.md](vm-supervisor.md) and
  [vm-supervisor-recovery.md](vm-supervisor-recovery.md).
- The guest agent still dials the host. `AttachChannels` dials the
  guest. Those meet when the guest listens.
- The datagram descriptor is handed to the agent. The agent must not
  read it. With `--vm-network` left at `nat`, it is not bridged to
  host NAT, so a guest booted with the flag on has no host network.
  `--vm-network=userspace` runs the per-slot egress gateway inside the
  supervisor. The node plist passes `--vm-network` `nat`. See
  [vm-network-opt-in.md](vm-network-opt-in.md) and
  [egress-gateway.md](egress-gateway.md).
- The supervised machine does not expose the serial console.
  `--serial-console` on the in-process runtime is unchanged.
- macOS 13 cannot save a paused VM. The save API is macOS 14. The
  minimum stays macOS 13, so `PauseAndSaveVM` returns the framework
  error there.

## Shutdown behavior

SIGTERM and SIGINT trigger a graceful drain before the process exits:

1. New pod creates are rejected immediately (the scheduler routes work
   elsewhere).
2. Every running pod is deleted through the normal path: preStop hooks
   and the guest shutdown RPC run. A named cache is written back only
   when that workload already exited 0 and the pod is allowed to write
   it. Drain of a pod that is still running does not replace the store.
3. Each pod gets its `terminationGracePeriodSeconds`; the total budget is
   `--shutdown-grace-period` (default 60s).
4. When that budget ends, or when draining is disabled
   (`--shutdown-grace-period=0`), `Engine.Close` force-stops every pod VM
   still running and releases its slot. That close does not replace a
   cache whose workload has not exited 0. The warm pool is paused
   during the drain and stopped as part of that close.
   A VM call that is still running after 30 seconds does not hold the
   close. The error is logged and that slot stays held until the call
   returns.

A second signal cancels the rest of the drain and still force-stops
every remaining pod VM (`Engine.Close`: slot release; a cache write-back
only if that workload already exited 0) before exiting 130. It does not
wait out `--shutdown-grace-period`.
A crash skips that stop. With `--vm-supervisor` left off, the next
process deletes leftover pod directories and does not boot them as
live machines. With the flag on, a supervisor that is still alive on
this boot is reattached and a dead supervisor follows the node-restart
settlement. A recorded host reboot is `HostRebooted` for `Never` on
either setting of the flag. See [Upgrades](#upgrades) and
[host-reboot.md](host-reboot.md).

## Upgrades

With `--vm-supervisor` left off (the default), drain the node before
each upgrade. A process restart or a crash on the same boot stops every
pod VM. The next process deletes the leftover pod disks and does not
resume those disks as live machines:

- `restartPolicy: Never` is marked `Failed` with reason `NodeRestarted`
  and is not started again. Its restart count is left as it was.
- `restartPolicy: Always` and `OnFailure`, and an empty policy, are
  started again. The container restart count increases by one.
- A pod that had already `Succeeded` or `Failed` keeps that phase and
  is not started again.

A host reboot whose `cache/pods/<uid>/started` ledger records another
boot is not that settlement. `Never` is `Failed` / `HostRebooted`. The
slot is not acquired, and with `--vm-supervisor=on` Recover does not
dial or wait on the five-minute dead-man. `Always`, `OnFailure`, and an
empty policy keep the one-restart credit and boot again. A missing
ledger, `{}`, unreadable JSON, a `pod_uid` that does not match the
directory, or a current boot that cannot be read stays on
`NodeRestarted`. See [host-reboot.md](host-reboot.md).

With `--vm-supervisor=on`, a supervisor that is still alive on this boot
and whose lease matches `cache/pods/<uid>` is reattached as `Running`.
The slot stays held, the disk and `control/agent-token` stay, and no new
VM is booted. A dead supervisor on this boot keeps the settlement above:
`Never` stays `Failed` / `NodeRestarted` with the slot free and the disk
removed, and `Always`, `OnFailure`, and an empty policy still boot
again. See [vm-supervisor-recovery.md](vm-supervisor-recovery.md).

Draining first lets the pods shut down through the normal path, so a
Job is not failed by the upgrade and an Always pod is not killed mid-run.

Image pull, VM boot, and the guest-agent dial are retried until they
succeed, the error is permanent, or the pod is deleted. The wait starts
at 1s, doubles, and is capped at 30s, with jitter. Image pull and VM
boot do not hold a slot during that wait: the slot is acquired
immediately before the VM is created, and a boot failure releases it
before the sleep. The guest-agent dial keeps the slot, because the VM
is already running. The pod stays `Pending` with reason `BackOff`, so a
ReplicaSet does not create a replacement. Auth denied, an invalid
image, a size or cycle limit, and a delta whose base is itself a delta
fail the pod and release the slot. A pull deadline or a registry read
stall is retried. Each dial attempt uses `--agent-ready-timeout`
(default 2m), which covers a boot of about 48s.

`Stop` polls the VM and returns when it has halted. It does not sit
out the rest of `terminationGracePeriodSeconds` after the guest is
already stopped. launchd's `ExitTimeOut` is the SIGTERM-to-SIGKILL
gap and has to be longer than `--shutdown-grace-period` (default 60s,
`DARWIN_NODE_SHUTDOWN_GRACE`) plus the 30s close and the 5s final
reap. A cache whose workload already exited 0 is committed before the
pod directory is removed. The supplied plist sets `ExitTimeOut` to 120,
which covers the defaults. Raise that integer when you raise the grace
period, or launchd kills the process before that commit runs.

## Configuration

`config.Config` and `config.Supervisor` are separate values. Precedence for both is defaults, then environment variables, then explicit flags. `buildCommand` in `cmd/darwin-node/main.go` calls `Config.MergeEnv` (`pkg/config/env.go`) and `(*Supervisor).MergeEnv` (`pkg/config/supervisor.go`) before the flags are registered, so an omitted flag keeps the environment value and a flag on the command line replaces it. `--help` prints those flag defaults after the environment has been applied. Node defaults come from `config.Default()` in `pkg/config/config.go`. Supervisor defaults come from `config.DefaultSupervisor()`.

A value that `Config.MergeEnv` or `(*Supervisor).MergeEnv` cannot parse is an error before flags are parsed, including before `--help`. For the node config that is a bad integer, duration, Kubernetes quantity, or graphics string, and `DARWIN_NODE_IMAGE_GC`, `DARWIN_NODE_ROTATE_SERVER_CERTIFICATES`, or `DARWIN_NODE_ROTATE_CLIENT_CERTIFICATES` set to anything other than `true`, `1`, `false`, or `0`. For the supervisor config it is a non-integer `DARWIN_NODE_SLOT` or a `DARWIN_NODE_VM_SUPERVISOR_DEADMAN` that is not a Go duration. A value that parses and then fails `Validate` (`pkg/config/validate.go` for the node, `(*Supervisor).Validate` for the supervisor) is an error when the command runs. The flag is already applied, so it can stand in for an environment value that would not validate. Node `Validate` rejects max VMs outside 1 or 2, warm slots outside 0–2, an unknown runtime or network mode, bridged mode with no interface, a negative duration, image GC thresholds out of range, a metrics address that is not `host:port` while metrics are on, a cache-writer entry that is not a namespace or `namespace/serviceaccount`, any non-empty `DARWIN_NODE_SSH_PASSWORD` or `VZ_SSH_PASSWORD`, client certificate rotation without `--bootstrap-kubeconfig`, either rotation flag with an empty cert directory, an `--image-policy` / `DARWIN_NODE_IMAGE_POLICY` path that is missing, empty, malformed, or names a key that cannot be read, and, on darwin, a memory budget where reserved memory plus twice `--slot-memory-cap` exceeds `hw.memsize` (equality is allowed; non-darwin skips that comparison). Combining a rotation flag with `--standalone` is rejected in `cmd/darwin-node` before the process joins. Supervisor `Validate` is described with the supervisor table below.

The first table is every variable `Config.MergeEnv` reads (`pkg/config/env.go`). The flag column is the matching `buildCommand` flag in `cmd/darwin-node/main.go`. Where that column is empty, there is no flag. The supervisor table is every variable `(*Supervisor).MergeEnv` reads. The "flags with no environment variable" table is every `buildCommand` flag that `MergeEnv` does not read. `DARWIN_NODE_ALLOW_LEGACY_GUEST` and `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM` are outside `pkg/config`; they are listed after the supervisor table.

`DARWIN_NODE_ALLOW_NAT_WORKLOADS`, `DARWIN_NODE_SERIAL_CONSOLE`, and `DARWIN_NODE_ENABLE_SSH_FALLBACK` turn on only for `true` or `1`. Any other non-empty value leaves them off and is not a parse error. An empty variable leaves the current value, except `DARWIN_NODE_METRICS_ADDRESS`: setting that variable to empty turns metrics off. `DARWIN_NODE_AGENT_TCP_FALLBACK` is read and ignored.

Host keep-away is subtracted from Allocatable. The defaults are 2 CPUs, 12Gi of memory (previously 4Gi), and 20Gi of ephemeral storage. Set them with `DARWIN_NODE_RESERVED_CPU`, `DARWIN_NODE_RESERVED_MEMORY`, and `DARWIN_NODE_RESERVED_EPHEMERAL`, or with `--reserved-cpu`, `--reserved-memory`, and `--reserved-ephemeral`. Values are Kubernetes quantities (`500m`, `6Gi`). Node capacity memory stays physical RAM (`hw.memsize`, the same value the host probe publishes as capacity). Allocatable memory is that capacity minus `--reserved-memory` (36Gi on a 48Gi host). The per-slot cap is not subtracted again.

`--slot-memory-cap` (`DARWIN_NODE_SLOT_MEMORY_CAP`, default `18Gi`) is the maximum guest RAM for one VM. It must be positive. An explicit zero is rejected. On darwin, `Validate` reads `hw.memsize` and refuses to start when reserved memory plus twice the slot cap is greater than that value. Equality is allowed. The factor of two is the two VM slots, not `--max-vms`. A host smaller than 48Gi must lower `--reserved-memory` and/or `--slot-memory-cap` or the process refuses to start. A process that cannot read physical RAM (non-darwin) skips the comparison. Admission rejects a container-0 memory request above the slot cap with reason `VMBudgetExceeded` before the allocatable check. An empty container-0 request is still 4Gi. A request below 512Mi is raised to that floor. Sidecar requests do not increase the guest RAM the VM is given; the later allocatable comparison still sums container memory requests. See [memory-reservation.md](memory-reservation.md).

`--vz-trace-out` and `DARWIN_NODE_VZ_TRACE_OUT` are off unless set. `MergeEnv` uses `LookupEnv` for that variable, so an empty value clears the path. The flag and the slot-cap flag are registered by `registerHardwareFlags`, which `buildCommand` calls after `MergeEnv`. An explicit flag wins. See [vz-trace.md](vz-trace.md).

| Variable | Default | Flag | Meaning |
|---|---|---|---|
| `DARWIN_NODE_NAME` | lower-cased hostname | `--nodename` | Kubernetes node name |
| `DARWIN_NODE_RUNTIME` | `vz` | `--runtime` | `vz` (hardware) or `fake` (tests/CI) |
| `DARWIN_NODE_MAX_VMS` | `2` | `--max-vms` | Concurrent VMs. Must be 1 or 2 |
| `DARWIN_NODE_RESERVED_CPU` | `2` | `--reserved-cpu` | CPUs withheld from Allocatable |
| `DARWIN_NODE_RESERVED_MEMORY` | `12Gi` | `--reserved-memory` | Memory withheld from Allocatable. Previously `4Gi`. Capacity stays physical RAM; allocatable is capacity minus this value |
| `DARWIN_NODE_SLOT_MEMORY_CAP` | `18Gi` | `--slot-memory-cap` | Maximum guest RAM for one VM. Must be positive. On darwin, reserved memory + 2×this cap must fit in `hw.memsize` (equality allowed). Registered by `registerHardwareFlags` |
| `DARWIN_NODE_VZ_TRACE_OUT` | empty (off) | `--vz-trace-out` | JSONL path for Virtualization.framework transitions. Mode 0600, opened exclusively. Empty turns the recorder off. A failed open fails `Create`. A later write error does not fail `Start` or `Stop`. Registered by `registerHardwareFlags` |
| `DARWIN_NODE_RESERVED_EPHEMERAL` | `20Gi` | `--reserved-ephemeral` | Ephemeral storage withheld from Allocatable |
| `DARWIN_NODE_WARM_SLOTS` | `0` | `--warm-slots` | Pre-booted idle VMs in free slots. Must be 0, 1, or 2 |
| `DARWIN_NODE_WARM_IMAGE` | empty | `--warm-image` | Image pre-booted into warm slots. Empty uses the most recently used image |
| `DARWIN_NODE_NETWORK_MODE` | `nat` | `--network-mode` | `nat` or `bridged`. `disabled` passes `Validate` and the VM still gets a NAT device unless the mode is `bridged` with an interface |
| `DARWIN_NODE_BRIDGE_INTERFACE` | empty | `--bridge-interface` | Required when the mode is bridged. Setting this while the mode is `nat` selects bridged. `VZ_BRIDGE_INTERFACE` is used only when this variable is empty, and it also selects bridged |
| `DARWIN_NODE_ALLOW_NAT_WORKLOADS` | `false` | `--allow-nat-workloads` | `true` or `1` skips the `nat-only` taint. The default still applies that taint |
| `DARWIN_NODE_CACHE_DIR` | `~/Library/Caches/io.darwin-node.node` | `--cache-dir` | Images, overlays, and named-cache stores |
| `DARWIN_NODE_CACHE_WRITERS` | empty (nobody) | `--cache-writers` | Comma-separated namespaces or `namespace/serviceaccount` allowed to write named caches back after exit 0. A pod must also set `cache-write.darwin.node/<name>: "true"`. See [cache-volumes.md](cache-volumes.md) |
| `DARWIN_NODE_ALLOWED_HOST_PATHS` | empty (deny all) | `--allowed-host-paths` | Comma-separated hostPath prefixes guests may use |
| `DARWIN_NODE_GRAPHICS` | `1920x1200@80` |  | `WxH@PPI`. `none` disables Metal |
| `DARWIN_NODE_LISTEN_ADDRESS` | `127.0.0.1` | `--listen-address` | Kubelet HTTP bind address. The flag wins. An empty address binds every interface |
| `KUBELET_PORT` | `10250` |  | Kubelet HTTP port. There is no flag |
| `DARWIN_NODE_ROTATE_SERVER_CERTIFICATES` | `false` | `--rotate-server-certificates` | Opt-in. Request kubelet serving certificates (signer `kubernetes.io/kubelet-serving`). Only `true`, `1`, `false`, and `0` parse. An explicit flag wins. darwin-node does not approve the CSR. The cert directory is created only when this or client rotation is on. See [node-certificates.md](node-certificates.md) |
| `DARWIN_NODE_ROTATE_CLIENT_CERTIFICATES` | `false` | `--rotate-client-certificates` | Opt-in. Bootstrap and rotate the node client certificate as `system:node:<nodename>` in `system:nodes`. Requires `--bootstrap-kubeconfig`. Same boolean parse as the server flag. Join waits until the certificate is signed. `Engine.New` still runs before that client exists, and the process does not call `SetSkewNodeClient`, so a supervisor-skew hold does not read the Node. See [vm-supervisor-versioning.md](vm-supervisor-versioning.md) |
| `DARWIN_NODE_BOOTSTRAP_KUBECONFIG` | empty | `--bootstrap-kubeconfig` | Kubeconfig used to create the first node client CSR. Required when client rotation is on |
| `DARWIN_NODE_CERT_DIR` | `~/Library/Application Support/io.darwin-node.node/pki` | `--cert-dir` | Directory for rotated `kubelet-*-current.pem` files. Mode `0700`. Required when either rotation flag is on. Created only then |
| `DARWIN_NODE_SHUTDOWN_GRACE` | `60s` | `--shutdown-grace-period` | Total drain budget on SIGTERM. launchd `ExitTimeOut` must be larger; see Shutdown behavior |
| `DARWIN_NODE_AGENT_READY_TIMEOUT` | `2m` | `--agent-ready-timeout` | Budget for each guest-agent dial and ready check |
| `DARWIN_NODE_SERIAL_CONSOLE` | `false` | `--serial-console` | `true` or `1` attaches the interactive break-glass port for `darwin-node console`. Every darwin/arm64 vz VM also gets `<cache>/pods/<uid>/serial.log` (mode 0600, rotated at 16 MiB to `serial.log.1`). That log is separate from this flag. `Stop` waits at most 2s for the copy, then closes the read end. Guest bytes in the file are hardware-pending. See [HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md) |
| `DARWIN_NODE_IMAGE_GC` | `true` | `--image-gc` | Delete unused images and cache stores under disk pressure. Only `true`, `1`, `false`, and `0` parse |
| `DARWIN_NODE_IMAGE_GC_HIGH_THRESHOLD` | `85` | `--image-gc-high-threshold` | Percent used at which GC starts. Must be 1–100 while GC is on |
| `DARWIN_NODE_IMAGE_GC_LOW_THRESHOLD` | `80` | `--image-gc-low-threshold` | Percent used at which GC stops. Must be below the high threshold |
| `DARWIN_NODE_IMAGE_GC_INTERVAL` | `5m` | `--image-gc-interval` | How often GC evaluates the cache filesystem |
| `DARWIN_NODE_METRICS_ADDRESS` | `127.0.0.1:9102` | `--metrics-address` | Prometheus bind. `off`, `disabled`, `-`, or empty disables it. Unset keeps the default. Not node_exporter's 9100 |
| `DARWIN_NODE_INSECURE_REGISTRIES` | empty | `--insecure-registry` | Comma-separated registries allowed over plain HTTP. Loopback is always allowed |
| `DARWIN_NODE_MAX_IMAGE_BYTES` | 256GiB | `--max-image-bytes` | Maximum declared or decompressed image size (`256 << 30` bytes) |
| `DARWIN_NODE_MAX_IMAGE_COMPRESSED_BYTES` | 256GiB | `--max-image-compressed-bytes` | Maximum compressed blob size (`256 << 30` bytes) |
| `DARWIN_NODE_IMAGE_DISK_HEADROOM` | 10GiB | `--image-disk-headroom` | Free bytes that must remain on the cache filesystem after an image write (`10 << 30` bytes) |
| `DARWIN_NODE_IMAGE_PULL_TIMEOUT` | `30m` | `--image-pull-timeout` | Deadline for one image pull |
| `DARWIN_NODE_IMAGE_READ_STALL` | `2m` | `--image-read-stall` | Fail a pull when a registry read makes no progress for this long |
| `DARWIN_NODE_IMAGE_POLICY` | empty (off) | `--image-policy` | Path to an image trust policy (YAML or JSON). Empty allows every admitted image. An omitted flag keeps this variable. A non-empty path that is missing, empty, malformed, or names an unreadable key fails `Validate` before the process serves. Registered by `registerImagePolicyFlags` after `MergeEnv`. See [image-policy.md](image-policy.md) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty |  | Turns on OpenTelemetry trace export |
| `DARWIN_NODE_ENABLE_SSH_FALLBACK` | `false` |  | `true` or `1` turns on SSH for images with no agent |
| `DARWIN_NODE_SSH_USER` | empty |  | SSH user. `VZ_SSH_USER` is used when this is empty |
| `DARWIN_NODE_SSH_PRIVATE_KEY_PATH` | empty |  | Key path. `VZ_SSH_PRIVATE_KEY_PATH` is used when this is empty |
| `DARWIN_NODE_SSH_PRIVATE_KEY_BASE64` | empty |  | Key bytes. `VZ_SSH_PRIVATE_KEY_BASE64` is used when this is empty |
| `DARWIN_NODE_SSH_KNOWN_HOSTS` | empty |  | known_hosts file for the SSH fallback |
| `DARWIN_NODE_SSH_HOST_KEY` | empty |  | OpenSSH authorized_keys line that pins the guest host key |
| `DARWIN_NODE_SSH_PASSWORD` | empty |  | Rejected at `Validate`, as is `VZ_SSH_PASSWORD`. Password auth is not a fallback |
| `DARWIN_NODE_AGENT_TCP_FALLBACK` | ignored |  | Setting it does nothing. The guest agent is reached only over vsock |

Kubernetes connection (same names Virtual Kubelet reads, plus the listen address above):

| Variable | Default | Meaning |
|---|---|---|
| `KUBECONFIG` | `~/.kube/config` | Kubeconfig path. Same as `--kubeconfig`. User should be `system:node:<nodename>` in group `system:nodes` |
| `APISERVER_CERT_LOCATION` / `APISERVER_KEY_LOCATION` | empty | Kubelet server cert and key. Required in cluster mode. No flag |
| `APISERVER_CA_CERT_LOCATION` | empty | Kubelet client CA. Required in cluster mode. No flag |

### Flags with no environment variable

These are registered in `buildCommand` and are not read from the environment. `--startup-timeout` is the zero duration: `config.Default()` does not set it.

| Flag | Default | Meaning |
|---|---|---|
| `--provider-id` | empty | Provider ID reported to the API server |
| `--disable-taint` | `false` | Drop `virtual-kubelet.io/provider` and `darwin.node/macos`. `darwin.node/os=macos:NoSchedule` stays on the node |
| `--log-level` | `info` | `debug`, `info`, `warn`, or `error`. The stock plist passes this flag |
| `--standalone` | `false` | Run the engine without joining a cluster |
| `--startup-timeout` | `0` | Passed to virtual-kubelet `Node.WaitReady`. `0` adds no deadline: the call waits until the node is Ready, the controller exits, or the process context ends |
| `--init-timeout` | `2m` | Maximum wait for each init container |

### Per-VM supervisor configuration

`(*Supervisor).MergeEnv` reads the variables below. An empty variable leaves the current value. Strings are lowercased before `Validate`. Role must be `agent` or `supervisor`. Mode must be `off` or `on`. Spawn must be `subprocess` or `launchd`. The dead-man duration must be positive. The slot must be `-1`, `0`, or `1`. Role `supervisor` requires slot `0` or `1` and a non-empty run directory. Mode `on` also requires a non-empty run directory. When the home directory cannot be resolved, the default run directory is empty and those two cases fail `Validate`.

The socket path limit for `--vm-supervisor-run-dir` is in [Socket path limit](#socket-path-limit).

| Variable | Default | Flag | Meaning |
|---|---|---|---|
| `DARWIN_NODE_VM_SUPERVISOR` | `off` | `--vm-supervisor` | `on` moves each VM into a slot supervisor. Any other value fails `Validate` |
| `DARWIN_NODE_ROLE` | `agent` | `--role` | `agent` or `supervisor` |
| `DARWIN_NODE_SLOT` | `-1` | `--slot` | Slot `0` or `1`. `-1` means unset. A non-integer is a parse error. Role `supervisor` requires `0` or `1` |
| `DARWIN_NODE_VM_SUPERVISOR_RUN_DIR` | `~/Library/Application Support/io.darwin-node.node/run` | `--vm-supervisor-run-dir` | Directory for `<run dir>/slot-N.sock` and the boot lease. Mode `0700`. On macOS the socket path must be at most 103 bytes |
| `DARWIN_NODE_VM_SUPERVISOR_DEADMAN` | `5m` | `--vm-supervisor-deadman` | After a disconnect while a VM is running, stop it once no agent has been connected for this long. Must be a positive Go duration |
| `DARWIN_NODE_VM_SUPERVISOR_SPAWN` | `subprocess` | `--vm-supervisor-spawn` | `subprocess` starts the slot with `Setsid`. `launchd` writes `/var/run/darwin-node/io.darwin-node.slot-N.plist` (`KeepAlive` false, no `RunAtLoad`) and runs `launchctl bootstrap` and `kickstart`. Create that directory mode 0700, owned by the GUI user, first. Do not install `deploy/launchd/io.darwin-node.slot-*.plist` |

### Environment variables outside `pkg/config`

These are not fields of `config.Config` or `config.Supervisor`, and they have no flag. An empty value leaves the behaviour off.

| Variable | Default | Meaning |
|---|---|---|
| `DARWIN_NODE_ALLOW_LEGACY_GUEST` | off | `1` or `true` (any case) skips `Adopt` or `EphemeralKeychain` only when the guest has no `adopt` or `ephemeral-keychain` capability, or answers `unknown_method`. Any other Adopt or keychain error still fails the pod. Read by `pkg/engine`. See [Guest Adopt](#guest-adopt) and [guest-keychain.md](guest-keychain.md) |
| `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM` | off | `1` or `true` (any case) makes `darwin-guest-agent` use the in-memory Adopt and keychain platforms. SimVZ sets it on the test child. The guest-image launchd job does not set it. Setting it inside a VM skips the real reseed and the real keychain |

### VM network

`(*VMNetwork).MergeEnv` in `pkg/config/vmnetwork.go` reads
`DARWIN_NODE_VM_NETWORK`. It is not a field of `Config` and it is not
in the tables above. `registerVMNetworkFlags` in
`cmd/darwin-node/vmnetwork.go` registers `--vm-network`. Precedence is
the same as the other flags: default, then the environment variable,
then an explicit flag.

| Variable | Default | Flag | Meaning |
|---|---|---|---|
| `DARWIN_NODE_VM_NETWORK` | `nat` | `--vm-network` | `nat` keeps `VZNATNetworkDeviceAttachment` on the in-process runtime and does not compile or push a `NetPolicySnapshot`. `userspace` runs the per-slot gVisor egress gateway inside the supervisor and is the only mode that compiles and pushes the snapshot. This is not `--network-mode` or `DARWIN_NODE_NETWORK_MODE`. `(*VMNetwork).MergeEnv` copies a non-empty variable onto the mode and does not validate. `registerVMNetworkFlags` runs after that, so an explicit flag replaces the variable and an empty variable leaves `nat` from `DefaultVMNetwork()`. `CheckStartup` trims and lowercases the mode, turns an empty value into `nat`, and is what `Validate` calls. The only rejected combination is `userspace` on the agent role when `--vm-supervisor` is off (`--vm-network=userspace requires --vm-supervisor=on`). The supervisor role accepts `userspace` with that flag off. `nat` has no supervisor requirement. Any other value fails with `vm network must be nat or userspace` |

v1 pods are egress-only: no cluster-routable pod IP, and the pod is not
a Service backend. The guest lease under userspace is `100.64.0.2`.
Gateway and DNS are `100.64.0.1`. ICMP is not forwarded. IPv4 fragments
are dropped. The node agent receives a dup of the NIC descriptor and
must not read it while the gateway runs. When the agent spawns a
supervisor with userspace on, it appends `--vm-network=userspace`,
because launchd does not inherit the agent environment. On `nat` that
command does not append `--vm-network`.

`deploy/launchd/io.darwin-node.node.plist` passes `--vm-network` `nat`.
Change that string to `userspace` and also set `--vm-supervisor=on`
plus a run directory. Do not set `DARWIN_NODE_VM_NETWORK` in that
plist's `EnvironmentVariables` while the flag is present: the explicit
flag wins, so an environment edit would not opt in. The historical
`io.darwin-node.slot-*.plist` files also pass `--vm-network` `nat`.
Do not install them. An agent started with `--vm-supervisor=on`
removes those jobs. `hack/dev-standalone.sh` passes `--vm-network=nat`.
There is no Helm value for this flag. See
[vm-network-opt-in.md](vm-network-opt-in.md).
With `userspace`, the agent pushes each pod's `NetPolicySnapshot` on
`ctrl.sock` after `StartVM`'s adopt, on `Recover` and re-adopt (the
agent's reconnect to a supervisor that is still running), and when the
compiled hash changes. `ApplySnapshot` replaces `Policy` and `Cluster`
under one lock. The compiler starts only in this mode, and only when a
list of pods, namespaces, services, nodes, endpointslices, and network
policies is allowed. `Forbidden` or `Unauthorized` emits `NetPolicyRBAC`
once and leaves the gateways on the built-in default deny. A supervisor
that omits capability `netpolicy` fails closed. A new pod is `Failed`
with reason `UserspaceNetPolicyUnsupported` before `StartVM`: no VM is
booted, the slot is released, the node is not cordoned, and the pod
does not stay `Pending` with reason `BackOff`. A VM already running is
held without `StopVM` and the node is cordoned
`SupervisorVersionSkew` / `UserspaceNetPolicyUnsupported`. A snapshot
push that fails for any other reason, after `StartVM`, stops the VM
and the engine retries the boot (`Pending` / `BackOff`). NAT stays
the default until a real `VZFileHandleNetworkDeviceAttachment` and
hardware-gate stage 3 have been run on a Mac Mini. Those checks have
not been run. See [egress-gateway.md](egress-gateway.md),
[netpolicy-push.md](netpolicy-push.md), and
[network-policy-snapshot.md](network-policy-snapshot.md).

## Helm (optional skeleton)

`deploy/helm/darwin-node` (chart 0.3.1, app version 0.3.0) installs RBAC for the Mac fleet.
The agent itself still runs on the Mac via launchd, not as a Linux pod.
The chart does not start VMs and does not render process arguments, so
there is no Helm value for `--vm-network`. The opt-in is the launchd
plist. See [vm-network-opt-in.md](vm-network-opt-in.md).

`runtimeClass.enabled` (default `false`) installs a RuntimeClass named
`darwin-vm`. Its scheduling block carries the static tolerations,
including `darwin.node/os=macos:NoSchedule`, and
`kubernetes.io/os=darwin`. The node publishes that taint on every
spec, including with `--disable-taint`. A pod that does not use the
RuntimeClass needs the same toleration or it will not schedule.
`admission.slotRequest` (default `false`,
Kubernetes 1.32+) adds `darwin.node/vm-slot: "1"` on container 0 when
that runtime class is set. `admission.podProfilePolicy.enabled`
(default `false`) renders
`deploy/admission/validatingadmissionpolicy.yaml`. The runtimeClassName
comparison uses `runtimeClass.name`. `failurePolicy` is `Fail`. Image,
budget, and pod-profile rules are in [admission.md](admission.md). See
[scheduling](scheduling.md).

The default `rbac.identity` is `node`. Install the chart for the notes,
and authenticate each Mac as `system:node:<nodename>` in group
`system:nodes`. That identity is what the Node authorizer and
NodeRestriction apply to, including `serviceaccounts/token` create for
pods on the node.

```bash
helm upgrade --install darwin-node deploy/helm/darwin-node \
  --set rbac.identity=serviceaccount \
  --set rbac.namespaces='{default,ci}'
```

`serviceaccount` is the fallback when a node client certificate cannot be
issued. Secret get, ConfigMap get, pod delete, pod status update, and
`serviceaccounts/token` create are Roles in the listed namespaces only.
A pod in any other namespace cannot receive a projected service account
token from this node.

That identity's ClusterRole also grants `get`, `list`, `watch`,
`create`, `update`, and `patch` on `nodes`, and `update` and `patch`
on `nodes/status`. The
supervisor-skew cordon is a JSON patch of the node object
(`spec.unschedulable` and `darwin-node.io/cordoned-by`), so it needs
`patch` on `nodes`. The agent does not call update. The rule is
cluster-wide, and NodeRestriction does not apply to a ServiceAccount,
so this account can change any node's spec. Prefer `rbac.identity=node`.

That ClusterRole also grants `get`, `list`, and `watch` on `pods`,
`services`, `namespaces`, `endpointslices` (`discovery.k8s.io`), and
`networkpolicies` (`networking.k8s.io`), plus `list` and `watch` on
`nodes` beside `get`, `create`, `update`, and `patch`. Those reads
feed the egress-only warning and `NetPolicySnapshot`. The compiler
uses them only when `--vm-network=userspace`. They are rendered only
when `rbac.identity=serviceaccount`. The default `node` identity
renders no Role and does not receive them. The Node authorizer may
already allow Services. It does not grant EndpointSlices,
NetworkPolicies, or namespace label reads through this chart. See
[network-policy-snapshot.md](network-policy-snapshot.md).

The default identity renders no ClusterRole. The Mac is
`system:node:<nodename>` in `system:nodes`. On Kubernetes 1.32 and 1.35 the
Node authorizer allows `create`, `update`, and `patch` on the node
object, and NodeRestriction allows `spec.unschedulable` and
annotations on that node's own object. It still rejects taint,
ownerReference, `spec.configSource`, and non-kubelet label changes.
A cluster that does not run the Node authorizer, or that grants this
user `patch` only on `nodes/status`, denies the spec patch. The GET
still runs. An operator cordon seen on that GET is left in place. A
denied patch leaves a cordon this agent meant to take unset, and
leaves one it already took until a client that can patch the node
object clears it. `python3 deploy/helm/darwin-node/check_rbac.py`
renders the chart with Helm 3 and checks these verbs. It is not part
of `go test`.

`--rotate-client-certificates` does not change that chart. `Engine.New`
and `Recover` run before the CSR is signed, and `cmd/darwin-node`
does not call `SetSkewNodeClient` afterwards, so a skew hold in that
process does not read the Node. See
[vm-supervisor-versioning.md](vm-supervisor-versioning.md) and
[security.md](security.md).

`imagePolicy.enabled` (default `false`) renders a ConfigMap named
`imagePolicy.name` (`darwin-node-image-policy`) whose `data.policy.yaml`
is `imagePolicy.policy`. The annotation `darwin.node/mount-path` is
`imagePolicy.mountPath` (`/etc/darwin-node/image-policy.yaml`). The
chart has no node pod, so it does not mount that ConfigMap and does
not pass `--image-policy`. Copy `policy.yaml` to `mountPath` on the
Mac, copy any `path:` public keys beside it, and set the flag or
`DARWIN_NODE_IMAGE_POLICY` on the launchd job. An empty policy string
still renders, and the node refuses to start on an empty file. The
worked file, the key copy, and the helm command are in
[image-policy.md](image-policy.md#helm).

## Homebrew (sketch)

See `deploy/homebrew/darwin-node.rb`. Not published; use as a starting
formula once binaries are notarized.
