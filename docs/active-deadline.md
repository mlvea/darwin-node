# Active deadline

A wedged `xcodebuild` or a deadlocked iOS Simulator UI test used to keep
its VM until somebody deleted the pod. darwin-node now stops that pod
the way the kubelet stops a pod that has been active longer than
`spec.activeDeadlineSeconds`.

The node does this itself. A virtual-kubelet provider is not the kubelet,
and nothing else on the node was reading the field. The API object is
not modified.

## Ceiling

```
--max-active-deadline duration   (default 90m)
DARWIN_NODE_MAX_ACTIVE_DEADLINE
```

The flag wins over the environment variable when both are set. `0`
disables the ceiling.

| spec.activeDeadlineSeconds | ceiling | deadline used |
| --- | --- | --- |
| unset | 90m | 90m, event `ActiveDeadlineDefaulted` (Normal) |
| greater than the ceiling | 90m | the ceiling, event `ActiveDeadlineClamped` (Warning) |
| set, and not greater | 90m | the spec, no admission event |
| unset | 0 | none |
| set | 0 | the spec |

The admission event is emitted before a VM slot is taken. Equality with
the ceiling is not a clamp. `90m` is 5400 seconds.

## When it fires

The clock starts at `status.startTime`, which is stamped when the node
accepts the pod (before the image pull), and is not moved when the pod
becomes Running. That is the kubelet's anchor.

When the engine clock reaches that instant, the node:

1. Cancels the pod.
2. Stops the VM if one was started.
3. Releases the slot. A release of a slot the pod never took does not
   free a slot that belongs to someone else.
4. Marks the pod Failed, reason `DeadlineExceeded`, message
   `Pod was active on the node longer than the specified deadline`.
5. Emits that reason as a Warning.

A deadline that arrives during the image pull cancels the pull and does
not boot a VM. A delete during the pull is not relabeled
`DeadlineExceeded`. This does not preempt a VM that is already booted
in order to give its slot to another pod. Expiry is the only path that
stops a running VM from this feature, and it stops that VM because its
own deadline elapsed.

`spec.activeDeadlineSeconds: 0` expires as soon as the pod is accepted,
so the VM is not booted.

## Restart and Adopt

A new process does not start the clock over. On a process restart the
pod keeps `status.startTime` from the object virtual-kubelet submits.
On a supervisor reattach the same field is kept. The remaining time is
`startTime + deadline - now`. A pod that is already past that instant
is Failed immediately. An adopted VM in that state is stopped and the
slot is released. A pod that still has time left is booted or
reattached and then stopped when the rest of the deadline elapses.

## Cluster policy

`deploy/admission-policy/active-deadline.yaml` is an optional reference.
It is not installed by the node agent.

- The validating policy (GA, `admissionregistration.k8s.io/v1`) rejects
  a pod that tolerates `darwin.node/os=macos` unless
  `spec.activeDeadlineSeconds` is set and at most 5400.
- The mutating policy (`admissionregistration.k8s.io/v1beta1`) writes
  5400 when the field is missing and lowers a larger value to 5400.
  Mutating admission runs before validating admission, so installing
  both accepts a pod that omitted the field. The validating policy
  alone forces the author to set it.

`MutatingAdmissionPolicy` is alpha and off by default in Kubernetes
1.32 and 1.33. It is beta, `v1beta1`, and on by default from 1.34.
A cluster with the gate off will reject the mutating manifest. The
node ceiling still applies there. This repository tracks Kubernetes
1.35, whose API has `v1beta1` and not `v1` for that kind.

The policies match tolerations of `darwin.node/os` with value `macos`
(or operator `Exists`). They do not match every pod.

## What this file does not change

The real Virtualization.framework `Stop` on a deadline has not been
run on Apple hardware in CI. The engine path is covered with the fake
runtime and with SimVZ, both on a virtual clock. See the pull request
for the hardware-pending note.
