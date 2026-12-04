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
mode 0700, owned by `_darwinnode`. `io.darwin-node.host-init` creates it
at boot and exits. The transient job is bootstrapped in `user/<uid>`,
the same uid as the agent, not in a GUI session.

On startup the supervised runtime deletes installed copies of
`io.darwin-node.slot-0.plist` and `io.darwin-node.slot-1.plist` from
`~/Library/LaunchAgents`, `/Library/LaunchAgents`, and
`/Library/LaunchDaemons`, and bootouts those labels in the GUI domain
(`gui/$UID/io.darwin-node.slot-N`, a leftover from older installs), the
`user/<uid>` domain, and the system domain. Those two
filenames are the only ones `SweepStaleSlotJobs` removes. The sweep
runs inside `supervised.New`, which `runtimeFor` calls only when
`--vm-supervisor=on`. A start that leaves the flag off does not delete
the plists and does not bootout the labels. The checked-in
`deploy/launchd/io.darwin-node.node.plist` does not pass
`--vm-supervisor`. `io.darwin-node.node.plist` is not deleted and is
not booted out. Its `RunAtLoad` and `KeepAlive` stay as checked in.

The files `deploy/launchd/io.darwin-node.slot-0.plist` and
`slot-1.plist` are the historical persistent form (`RunAtLoad` true,
`KeepAlive` `SuccessfulExit` false, run dir
`/var/lib/darwin-node/run`). Do not install them. The first start after
an upgrade removes copies of those exact filenames and bootouts the
labels. Until that process starts, an old plist can still respawn a
supervisor with no VM.

Default spawn remains subprocess. Subprocess supervisors are not
launchd jobs.

## Mac Mini reboot checklist

This procedure has not been run on a Mac. The in-process tests named in
[testing.md](testing.md) are what CI runs.
`TestHostRebootFailsNeverPodsWithoutDial` settles both `Never` pods in
under one second of wall time and does not advance its fake clock.
There is no 3-second timer in the process. Three seconds is the
observation window below.

`installHostReboot` wraps every runtime, so a recorded reboot still
settles `restartPolicy: Never` as `HostRebooted` when
`--vm-supervisor` is off. The supervisor slot table and
`SweepStaleSlotJobs` exist only for a process started with the flag
on. After `shutdown -r now`, launchd reloads the checked-in node
plist, which does not pass the flag. `/var/run` is wiped by the
reboot, so a transient job under `/var/run/darwin-node` is already
gone. Persistent slot plists stay until a process with
`--vm-supervisor=on` starts.

1. Start darwin-node with `--vm-supervisor=on` and two pods, both
   `restartPolicy: Never`, both `Running`. With the default
   `--max-vms` of 2, the engine slot table (`pkg/capacity`) and the
   supervisor adapter (`HeldSlots` / `FreeSlots`) are 2 used / 0 free.
   Those counts are not a Node status field and no command prints them.
   `darwin-node debug-dump` builds a fake runtime and a sample pod. It
   is not this check. Two `Running` VMs are the operator-visible stand-in
   before the reboot. The in-process test asserts the counts.

2. Confirm each `cache/pods/<uid>/started` is mode 0600 and records
   the current boot: `kern_boottime_sec` and `kern_boottime_usec` from
   `sysctl kern.boottime`, and `host_boot_id` from
   `kern.bootsessionuuid` when that sysctl succeeds. `pod_uid` matches
   the directory name.

3. `sudo shutdown -r now`.

4. The process that runs Recover must be started with
   `--vm-supervisor=on`. The checked-in node plist does not pass that
   flag. `RunAtLoad` and `KeepAlive` will start it from
   `/Library/LaunchDaemons/io.darwin-node.node.plist` after the reboot.
   That unflagged process still settles `HostRebooted`, and it does
   not sweep slot plists and has no supervisor slot table. Boot that
   job out for this check (`sudo launchctl bootout
   system/io.darwin-node.node` when it was loaded from LaunchDaemons),
   then start one darwin-node with `--vm-supervisor=on` and the same
   cache. Do not edit the plist. Within 3 seconds of that flagged
   process being up:

   - Both pods are `Failed`, reason `HostRebooted`, message
     `host rebooted while the pod was running; the workload was not
     started again`, container exit code 1, restart count left as it
     was. Neither `Never` pod acquires a slot.
   - The engine slot table and the supervisor adapter are 0 used / 2
     free. The supervisor table exists because this process was started
     with the flag on. The counts are what
     `TestHostRebootFailsNeverPodsWithoutDial` asserts. They are not
     printed by a command.
   - `launchctl print user/$UID/io.darwin-node.slot-0` and
     `launchctl print user/$UID/io.darwin-node.slot-1` do not find those
     jobs. The sweep also bootouts `system/io.darwin-node.slot-0` and
     `system/io.darwin-node.slot-1`.
   - `io.darwin-node.slot-0.plist` and `io.darwin-node.slot-1.plist`
     are absent from `~/Library/LaunchAgents`,
     `/Library/LaunchAgents`, and `/Library/LaunchDaemons`. A plist
     with any other name is left in place.
   - `io.darwin-node.node.plist` is still the checked-in file. The
     sweep does not delete it and does not bootout
     `io.darwin-node.node`. Load that same file again
     (`sudo launchctl load /Library/LaunchDaemons/io.darwin-node.node.plist`
     when that is where it is installed) so the node-agent job is
     loaded. If the unflagged job was left running, the
     `HostRebooted` lines can still pass and the plist and slot-table
     lines do not.

Pass: every bullet in step 4 holds for the flagged process, and the
node-agent job loaded afterward is still the checked-in plist. Fail: a
pod stays `Running` or is `Failed` / `NodeRestarted`, a slot stays
held, either slot plist remains after that flagged start, or the
node-agent plist was replaced.

`Always`, `OnFailure`, and an empty restart policy are outside this
checklist. They keep the one-restart credit and are not marked
`HostRebooted`.

## What a same-boot restart still does

The lease `host_boot_id` and the supervisor process start time still
reject a PID that another daemon reused. That check runs only when
Recover is dialing, which is the same-boot path and the legacy-ledger
path. A proved host reboot does not reach it.

The same rules are repeated for operators in
[limitations.md](limitations.md), [architecture.md](architecture.md),
[installation.md](installation.md), and [testing.md](testing.md).
The in-process tests named there are what CI runs. The Mac Mini steps
are [the checklist above](#mac-mini-reboot-checklist). That reboot has
not been run.
