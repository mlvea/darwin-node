# Opting into the userspace guest NIC

`--vm-network` selects the guest NIC. The shipped default is `nat`.
`userspace` runs the per-slot egress gateway inside that slot's
supervisor. Leave the default until the Mac Mini checks in
[egress-gateway.md](egress-gateway.md) have passed.

This is not `--network-mode` and not `DARWIN_NODE_NETWORK_MODE`. Those
choose NAT, bridged, or disabled for the node. `--vm-network` chooses
how the guest NIC is attached.

## Launchd

`deploy/launchd/io.darwin-node.node.plist` passes `--vm-network` with
the value `nat`. To opt in, change that one string to `userspace` and
also start the agent with supervisors on:

```
--vm-supervisor=on
--vm-supervisor-run-dir=/var/lib/darwin-node/run
```

Create that directory mode `0700`, owned by the GUI user, before the
first boot. The agent appends `--vm-network=userspace` when it spawns
each slot. Launchd does not pass the agent environment into that
child, so the flag has to be an argument.

Do not also set `DARWIN_NODE_VM_NETWORK` in the plist's
`EnvironmentVariables` while `--vm-network` is present. An explicit
flag replaces the environment value, so editing only the variable
would leave the process on `nat`.

`deploy/launchd/io.darwin-node.slot-0.plist` and `slot-1.plist` pass
`--vm-network` `nat` as well. Do not install those files. They are the
historical persistent jobs. A copy that is installed is removed when a
supervised agent starts. The supervisor role accepts `userspace` on
its own; it does not need `--vm-supervisor=on`.

`hack/dev-standalone.sh` passes `--vm-network=nat` on the dev process.

## Startup check

The process refuses to start when the agent role selects `userspace`
and `--vm-supervisor` is off. The error is
`--vm-network=userspace requires --vm-supervisor=on`. The supervisor
role may select `userspace` with that flag left off. `nat` has no
supervisor requirement. Any other value fails validation. `--network-mode`
is not part of this check.

## Helm

`deploy/helm/darwin-node` installs RBAC. It does not run the agent and
does not render process arguments. The opt-in is the launchd plist on
the Mac.

## What userspace changes

The gateway enforces a `NetPolicySnapshot` pushed over `ctrl.sock`.
A supervisor that does not advertise capability `netpolicy` does not
receive a userspace pod: the pod fails with reason
`UserspaceNetPolicyUnsupported` and no VM is started. A pod that is
already running is held until that supervisor exits. See
[netpolicy-push.md](netpolicy-push.md).

Linux tests drive that path on SimVZ: `StartVM` with the gateway on,
an egress deny snapshot, a later generation, and a supervisor that
omits `netpolicy`. The hardware checks are still outstanding.
