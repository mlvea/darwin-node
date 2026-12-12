# Grokbuild status

## 2026-12-04 (Asia/Singapore)

S-15 is code done, hardware-pending (Stage 0B). The node agent is a
system LaunchDaemon as `_darwinnode` (Q20 option b). A one-shot root
job, `io.darwin-node.host-init`, creates `/var/run/darwin-node` and
`/var/lib/darwin-node` at mode 0700, applies `pmset -a sleep 0` and the
`kern.maxfiles` floor of 65536, and loads the comment-only pf anchor
`com.apple/darwin-node` when NAT mode is configured. It then exits.
There is no long-lived root helper and no root IPC socket.

The process refuses euid 0 unless `--allow-root` is set. Supervisors
bootstrap into `user/<uid>`, the same uid as the agent, because
`.vzvmsave` files are hardware-encrypted per user. GUI-session
LaunchAgents are not the production path. Host writes that this change
could edit without colliding with open pull requests now refuse to
follow a planted symlink (`internal/safepath`).

Open risks:

- Stage 0B has not been run on a Mac Mini. SEP keybag behaviour with
  no console user, headless `saveMachineStateTo` /
  `restoreMachineStateFrom`, userspace-netstack LAN egress, and symlink
  rejection during teardown are unverified. If restore fails with
  `AKSError -536870174` only while the console is logged out, record
  the trace and evaluate GUI-bootstrapped supervisors as a fallback.
- `RunningAsRoot` and `KeychainLocked` reasons on `HostConfigCurrent`
  wait until PR #104 merges. This tree does not add them.

Next priority: run Stage 0B on a Mac Mini with no console user logged
in. After #104 merges, publish those host-config reasons and sweep the
docs that still describe a root daemon or a `gui/<uid>` LaunchAgent
(`docs/installation.md`, `SECURITY.md`, `docs/security.md`, `README.md`,
`docs/limitations.md`, `docs/testing.md`).
