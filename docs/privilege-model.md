# Privilege model

The node agent does not run as root. Design decision Q20, option (b):
a system-domain LaunchDaemon drops to the dedicated account
`_darwinnode`, and a separate one-shot root job applies the static host
settings and exits. There is no long-lived root helper and no root IPC
socket.

GUI-session LaunchAgents (`gui/<uid>`) are not used. A LaunchAgent in a
GUI session hits Local Network Privacy prompts (TN3179) and depends on
FileVault auto-login. Supervisors run as the same uid as the agent.
Virtualization.framework encrypts `.vzvmsave` state per user, so a
supervisor under a different uid cannot restore a machine the agent
saved.

Stage 0B in [hardware-gate.md](hardware-gate.md) is the hardware check
for this model. It has not been run. If headless save and restore fail
with `AKSError -536870174` only while the console is logged out, record
the trace and evaluate GUI-bootstrapped supervisors as a fallback.
Until that result exists, option (b) is the installed shape.

## Account

| Field | Value |
| --- | --- |
| Name | `_darwinnode` |
| UID / GID | a free id in 400–499 (450 when it is free) |
| Shell | `/usr/bin/false` |
| Home | `/var/lib/darwin-node/home` |
| Login | none (`Password` `*`, `IsHidden` 1) |

`scripts/install-service-user.sh` creates the user and group with
`dscl`, the home directory at mode 0700, and a keychain at
`~/Library/Keychains/darwin-node.keychain-db`. The keychain password is
empty. That is local preparation for a Virtualization.framework
identity in the Secure Enclave, not a cluster secret. `--dry-run` prints
the commands and does not call `dscl` or `security`. If the account
already exists with a different uid, shell, home, or hidden flag, the
script exits non-zero and does not change those attributes.

## Jobs

| Job | User | Lifetime |
| --- | --- | --- |
| `io.darwin-node.host-init` | root (`wheel`) | `RunAtLoad`, `KeepAlive` false. Exits. |
| `io.darwin-node.node` | `_darwinnode` | `RunAtLoad`, `KeepAlive` true, `SessionCreate` true |

`SessionCreate` gives `_darwinnode` a security session so the Secure
Enclave can be used with nobody logged in at the console.
`ExitTimeOut` on the node job stays 120, above `--shutdown-grace-period`
(default 60s) plus the 30s close and 5s reap. The node plist still
passes `--vm-network nat`. Change that one argument to `userspace` to
opt into the per-slot egress gateway. Do not set
`DARWIN_NODE_VM_NETWORK` beside that argument.

The agent refuses to start when its effective uid is 0 unless
`--allow-root` is set. The flag defaults off. It is break-glass: state
written as root is not in the `_darwinnode` keybag. The same check
applies to `--role=supervisor`.

Transient supervisor jobs, when `--vm-supervisor-spawn=launchd`, are
written under `/var/run/darwin-node` and bootstrapped into
`user/<uid>`. They do not set `UserName` (that key is for root daemons
loading a job into another account). The default spawn is `subprocess`,
which inherits the agent's uid. `deploy/launchd/io.darwin-node.slot-*.plist`
is the historical persistent form. Do not install those files.

## What host-init does

`deploy/launchd/darwin-node-host-init.sh`, installed at
`/usr/local/libexec/darwin-node-host-init`, only:

1. Creates `/var/run/darwin-node` and `/var/lib/darwin-node` at mode
   0700, owned by `_darwinnode:_darwinnode`, when they are missing. If
   either path is a symlink, is not a directory, has group or world
   bits, or is owned by someone else, the script exits non-zero and
   leaves it unchanged. Parents such as `/var` may be symlinks. The
   final component may not.
2. Raises `kern.maxfiles` and `kern.maxfilesperproc` to at least 65536
   when the current value is lower. It does not lower a higher value.
3. Runs `pmset -a sleep 0`. That is the sleep field Stage 0 checks. It
   does not set `disksleep` or enable IP forwarding.
4. When `DARWIN_NODE_NETWORK_MODE` is `nat` or empty, loads
   `DARWIN_NODE_PF_ANCHOR` (default `/etc/pf.anchors/darwin-node`) into
   the anchor `com.apple/darwin-node`. Stock macOS `pf.conf` evaluates
   `anchor "com.apple/*"`, so the main ruleset is not rewritten. The
   anchor file has no pass or block rules. A symlink anchor is refused.
   `bridged`, `disabled`, and `userspace` skip `pfctl`.

The script is idempotent. A second boot with the directories already
correct exits 0.

## Install

On the Mac, as root, from a checkout:

```bash
sudo bash scripts/install-service-user.sh
sudo install -d -m 0755 /usr/local/libexec /etc/pf.anchors /var/log/darwin-node
sudo install -m 0755 deploy/launchd/darwin-node-host-init.sh /usr/local/libexec/darwin-node-host-init
sudo install -m 0644 deploy/launchd/pf.darwin-node.anchor /etc/pf.anchors/darwin-node
sudo install -m 0644 deploy/launchd/io.darwin-node.host-init.plist /Library/LaunchDaemons/io.darwin-node.host-init.plist
sudo install -m 0644 deploy/launchd/io.darwin-node.node.plist /Library/LaunchDaemons/io.darwin-node.node.plist
# Edit nodename, kubeconfig, and listen address in the node plist first.
sudo launchctl bootstrap system /Library/LaunchDaemons/io.darwin-node.host-init.plist
sudo launchctl bootstrap system /Library/LaunchDaemons/io.darwin-node.node.plist
```

host-init runs at load and exits. Confirm the directories:

```bash
stat -f '%Su:%Sg %OLp' /var/run/darwin-node /var/lib/darwin-node
launchctl print system/io.darwin-node.node | head
```

The owner is `_darwinnode:_darwinnode` and the mode is `700`. The node
job's uid is not 0.

Copy the signed binary to `/usr/local/bin/darwin-node` before bootstrapping
the node job. Codesign is unchanged: one binary, the virtualization
entitlement, two roles.

## Upgrade from a root LaunchDaemon

Older installs ran `io.darwin-node.node` as root, with no `UserName`,
and described supervisors as `gui/<uid>` LaunchAgents.

1. `sudo launchctl bootout system/io.darwin-node.node`. Bootout does not
   delete the plist.
2. Run `scripts/install-service-user.sh`.
3. Replace `/Library/LaunchDaemons/io.darwin-node.node.plist` with the
   plist from this tree (`UserName` and `GroupName` `_darwinnode`,
   `SessionCreate` true, `ExitTimeOut` still above the grace period).
4. Install the host-init plist, script, and pf anchor as above.
5. `sudo launchctl bootout gui/$(id -u)/io.darwin-node.slot-0` and
   `slot-1` if those jobs were loaded, and delete any copies of
   `io.darwin-node.slot-0.plist` and `slot-1.plist` under
   `~/Library/LaunchAgents`, `/Library/LaunchAgents`, and
   `/Library/LaunchDaemons`. Do not delete `io.darwin-node.node.plist`.
6. Move cache, kubeconfig, and certificates that root created under
   `/var/lib/darwin-node` to `_darwinnode:_darwinnode` with mode 0700
   on the directories. A root-owned `.vzvmsave` cannot be restored by
   the service account. Plan a cold boot of guests after the cut.
7. Bootstrap host-init, then the node job.

`--allow-root` is not the upgrade path. It keeps writing keybag state
as root.

## Host writes

Volume directories, image cache files, disk clones, logs, transient
plists, and cache sweeps that this tree owns open and remove paths with
`O_NOFOLLOW` from a directory file descriptor (`internal/safepath`). A
symlink at the final component or its parent is an error and is left in
place, except a delete of that final symlink, which unlinks the link
and does not follow it. Garbage collection refuses a symlink anywhere
under the cache root and does not unlink it. Image pull, pod create,
and pod teardown still have paths that follow a parent symlink. Those
files are in open pull requests and are listed in the privilege-model
pull request until they can be confined without colliding.
