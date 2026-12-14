# Guest NIC: userspace by default

`--vm-network` selects the guest NIC. The default is `userspace`.
`nat` (`VZNATNetworkDeviceAttachment`) remains available and is
deprecated: it leaks `vmenet` interfaces and `bootpd`'s lease pool
exhausts on per-pod MACs. Selecting it logs a warning and, once the
node is configured, records a Warning event on the Node
(`VMNetworkNATDeprecated`).

`userspace` runs the per-slot egress gateway inside that slot's
supervisor. It does not silently fall back to NAT. The agent role
must pass `--vm-supervisor=on`.

This is not `--network-mode` and not `DARWIN_NODE_NETWORK_MODE`. Those
choose NAT, bridged, or disabled for the node. `--vm-network` chooses
how the guest NIC is attached.

MTU, socket buffers, the datagram sysctl gate, and DHCP option 26 are
in [vm-net-mtu.md](vm-net-mtu.md). The hardware throughput check is
[netbench.md](netbench.md).

## Launchd

`deploy/launchd/io.darwin-node.slot-0.plist` and `slot-1.plist` pass
`--vm-network` `userspace`. Do not install those files. They are the
historical persistent jobs. The supervisor role accepts `userspace`
on its own; it does not need `--vm-supervisor=on`.

`deploy/launchd/io.darwin-node.node.plist` still passes `nat`. That
file is also changed by the unprivileged-daemon work (UserName and
SessionCreate). The flag flip waits on that change and is backlog.
An installed agent that still passes `nat` logs the deprecation
warning and keeps the old attachment.

When the agent is on `userspace`, the command it uses to spawn each
slot appends `--vm-network=userspace` and `--vm-net-mtu`. When the
agent is on `nat`, that command appends `--vm-network=nat`, because
the child's own default is now userspace. Launchd does not pass the
agent environment into that child, so the flag has to be an argument.

Do not also set `DARWIN_NODE_VM_NETWORK` in the plist's
`EnvironmentVariables` while `--vm-network` is present. An explicit
flag replaces the environment value.

`hack/dev-standalone.sh` passes `--vm-network=userspace` and
`--vm-supervisor=on`.

## Startup check

`pkg/config.CheckStartup` is the process-start hook. `(*VMNetwork).Validate`
calls it. The mode is trimmed and lowercased, and an empty value becomes
`userspace`. A zero `--vm-net-mtu` becomes 1500. Values outside
1500–32768 fail.

The rejected combination for the mode is `userspace` on the agent role
when `--vm-supervisor` is off. The error starts with
`--vm-network=userspace requires --vm-supervisor=on` and names the
deprecated flag. The supervisor role may select `userspace` with that
flag left off. `nat` has no supervisor requirement.

Userspace also refuses to start when an Ethernet frame (MTU plus 14
bytes) is larger than `net.local.dgram.maxdgram` or
`net.local.dgram.recvspace`. The error names both sysctls. Linux tests
skip that comparison.

A value other than `nat` or `userspace` fails validation
(`vm network must be nat or userspace`). `--network-mode` and
`DARWIN_NODE_NETWORK_MODE` are not part of this check.

## Helm

`deploy/helm/darwin-node` installs RBAC. It does not run the agent and
does not render process arguments. The NIC choice is the launchd plist
on the Mac.

## What userspace changes

The gateway enforces a `NetPolicySnapshot` pushed over `ctrl.sock`.
A supervisor that does not advertise capability `netpolicy` does not
receive a new userspace pod. `Start` returns before `StartVM`. The
error is permanent, so the pod is `Failed` with reason
`UserspaceNetPolicyUnsupported` and no VM is started. It does not stay
`Pending` with reason `BackOff`. A VM that is already running is a
different path: the agent does not call `StopVM`, the slot stays held,
and the node is cordoned until that supervisor exits. A snapshot push
that fails for any other reason, after `StartVM`, stops the VM and the
engine retries the boot. See [netpolicy-push.md](netpolicy-push.md).

Linux tests drive that path on SimVZ: `StartVM` with the gateway on,
an egress deny snapshot, a later generation, and a supervisor that
omits `netpolicy`. The hardware checks are still outstanding.
