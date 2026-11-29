# Host reboot reconciliation

A physical reboot (power loss, panic, macOS update) kills every
Virtualization.framework VM and every per-VM supervisor. `/var/run` is
wiped. The pod cache is not: `cache/pods/<uid>/` still holds the disk,
the agent token, and the started ledger. darwin-node has to tell that
case from a node-agent restart, where the supervisors are still alive
and the sockets come back in a moment.

The supervisor hello and the slot lease already carry `host_boot_id`
(Darwin `kern.bootsessionuuid`, Linux `/proc/sys/kernel/random/boot_id`).
That value fences a live supervisor against PID reuse on the same boot.
It lives in the run directory (`/var/lib/darwin-node/run` in the
historical plists), which survives a reboot, and it is empty on a lease
written before the fence existed. It is not the VM `boot_id`.

## What is recorded

When a pod reaches `Running`, the engine writes
`cache/pods/<uid>/started`:

```json
{
  "pod_uid": "<uid>",
  "host_boot_id": "<kern.bootsessionuuid or boot_id>",
  "kern_boottime_sec": 1700000100,
  "kern_boottime_usec": 7
}
```

`kern_boottime_sec` and `kern_boottime_usec` are Darwin
`sysctl kern.boottime`. On Linux the seconds are `btime` from
`/proc/stat` and the microseconds are 0. `host_boot_id` is omitted when
the kernel does not provide one. The file is mode 0600, replaced by
rename. A later sidecar restart rewrites the same boot. The node-agent
plist is not involved.

## Recover

`Engine.Recover` classifies each real directory under `cache/pods`
before it dials a supervisor. Warm-pool names (`darwin-warm-`) are
skipped. A symlink at `cache/pods` is skipped.

A recorded identity differs from the current one when the recorded
`kern.boottime` is non-zero and the seconds or microseconds differ, or
when both `host_boot_id` values are non-empty and differ. An empty
recorded identity does not differ. A current identity that cannot be
read does not differ. Those pods keep today's node-restart settlement:
`RestartPolicy` `Never` becomes `Failed` with reason `NodeRestarted`,
and `Always` or `OnFailure` receives one restart credit and boots
again. A missing `started` file, `{}`, unreadable JSON, or a `pod_uid`
that does not match the directory name is an empty identity.

When every pod directory carries a differing identity, Recover does not
dial and does not wait on the supervisor dead-man (five minutes). Slots
start free, so they are not acquired and not released a second time.
`Never` is settled `Failed` with reason `HostRebooted` and message
`host rebooted while the pod was running; the workload was not started
again`. The container exit code is 1. The restart count stays the count
already on the pod. `Always` and `OnFailure` are not marked
`HostRebooted`; they take the existing restart credit and boot once.

A mix of a legacy ledger and a rebooted ledger still dials, because the
legacy pod keeps today's path. The rebooted uid is passed on the
Recover context. That slot's lease is removed and the slot is not
dialed. A lease whose `host_boot_id` differs from the current one is
the same: the lease file is removed and the slot is not dialed. An
empty `host_boot_id` on a lease is still the generic fence and still
stops the slot, which dials.

A node-agent restart on the same boot re-adopts live supervisors. The
container workload is not sent again when the handshake says it already
started. Killing the node-agent (`kill -9`) does not change
`kern.boottime` or `host_boot_id`.

## Launchd

Per-VM supervisor jobs that the agent submits with
`--vm-supervisor-spawn=launchd` are written under
`/var/run/darwin-node/io.darwin-node.slot-N.plist` (mode 0600).
`KeepAlive` is false. There is no `RunAtLoad` key. `/var/run` is wiped
on reboot, so launchd does not reload them. The directory must exist,
mode 0700, owned by the GUI user. launchd does not create it.

On startup the supervised runtime deletes installed copies of
`io.darwin-node.slot-0.plist` and `io.darwin-node.slot-1.plist` from
`~/Library/LaunchAgents`, `/Library/LaunchAgents`, and
`/Library/LaunchDaemons`, and bootouts those labels in the GUI and
system domains. `io.darwin-node.node.plist` is not deleted and is not
booted out. Its `RunAtLoad` and `KeepAlive` stay as checked in.

The files `deploy/launchd/io.darwin-node.slot-0.plist` and
`slot-1.plist` are the historical persistent form (`RunAtLoad` true,
`KeepAlive` `SuccessfulExit` false, run dir
`/var/lib/darwin-node/run`). Do not install them. The first start after
an upgrade removes copies of those exact filenames and bootouts the
labels. Until that process starts, an old plist can still respawn a
supervisor with no VM.

Default spawn remains subprocess. Subprocess supervisors are not
launchd jobs.

## What a same-boot restart still does

The lease `host_boot_id` and the supervisor process start time still
reject a PID that another daemon reused. That check runs only when
Recover is dialing, which is the same-boot path and the legacy-ledger
path. A proved host reboot does not reach it.

The same rules are repeated for operators in
[limitations.md](limitations.md), [architecture.md](architecture.md),
[installation.md](installation.md), and [testing.md](testing.md).
The in-process tests named there are what CI runs. A Mac Mini reboot
has not been run.
