# Pod lifecycle conditions and fairness telemetry

darwin-node publishes three conditions on every pod it accepts, plus a
Prometheus series a multi-team node can audit. Fairness itself stays in
Kueue (`UsageBasedAdmissionFairSharing`, non-preempting). Image locality
stays in the kube-scheduler `ImageLocality` plugin, fed by
`Node.Status.Images` and digest node labels. This process does not ship a
scheduler plugin or extender, and it does not preempt a VM that has booted.

## Conditions

The four standard pod conditions stay first. These three follow them.
`LastTransitionTime` changes only when the condition status changes. A
restart that finds the same status on the API object keeps that timestamp
and does not emit the event again. A recovered live VM stays True through
the guest-agent redial.

| Condition | Status | Reason | When |
| --- | --- | --- | --- |
| `darwin.node/ImageReady` | False | `ImagePulling` | A registry image is being pulled and the pod does not hold a VM slot. |
| `darwin.node/ImageReady` | True | `ImageCacheHit` | The image came from the local cache, a host directory, or a warm VM. The fake runtime reports this because it does not pull. |
| `darwin.node/ImageReady` | True | `ImagePulled` | A registry pull finished and the image was not already committed in the cache. |
| `darwin.node/ImageReady` | False | `ImagePullFailed` | Auth failed, the pull budget was spent, the signature was invalid, or policy denied the image. |
| `darwin.node/VMSlotAllocated` | False | `WaitingForLocalSlot` | The pod does not hold a committed slot. The message is `waiting for a local VM slot`. |
| `darwin.node/VMSlotAllocated` | True | `SlotAcquired` | The pod holds slot 0 or 1 after the boot attempt is committed. The message is exactly `slot=0` or `slot=1`. |
| `darwin.node/VMReady` | False | `ColdBootAdopted` | The guest agent is not ready and boot has not failed. A finished pod uses the message `vm is not running`. |
| `darwin.node/VMReady` | True | `ColdBootAdopted` | The guest agent is ready. Warm adopt and a recovered VM use this reason too. |
| `darwin.node/VMReady` | True | `SnapshotRestored` | Reserved. This build does not restore from a snapshot and does not emit the reason unless a previous process already published it. |
| `darwin.node/VMReady` | False | `BootFailed` | Create or Start failed, or the guest agent never became ready after a committed boot. An image failure is not a boot failure. |

Each reason is also an Event. `ImagePullFailed` and `BootFailed` are
warnings. The others are normal. An event is recorded once per status and
reason. A restart that already has that status and reason on the pod does
not record it again.

## Slot after pull and verify

The internal 1-of-2 VZ slot is taken only after image pull and signature
verification return successfully, and only for the Create/Start attempt.
A pull backoff does not hold the slot. `darwin_node_pods_stage1_pulling`
counts bound pods in that window.

A registry auth failure (`unauthorized`, `authentication required`,
`auth denied`, `forbidden`) fails the pod on the first attempt with phase
Failed and reason `ImagePullFailure`. A transient pull error (timeout,
connection refused, a stalled read) is retried up to 5 times with the same
backoff as boot, then fails the same way. Failing the pod returns the
scheduler's extended resource `darwin.node/vm-slot`. The internal slot was
never taken.

These stay as they were:

- `ImageSignatureInvalid` and `ImagePolicyDenied` are not rewritten to `ImagePullFailure`.
- A size limit or a layer-cycle limit stays reason `Failed`.
- VM boot and guest-agent dial are not capped at 5. A running VM keeps its slot while the agent is redialed.

`SnapshotRestored` is not implemented. Do not treat a warm adopt as a restore.

## Metrics

Scrapes use the existing registry. `darwin_node_image_pull_duration_seconds`
is the existing pull histogram (`Metrics.PullDuration` / `ObservePull`).
Cache hits do not observe it. There is no second histogram under that name.

`darwin_node_vm_boot_duration_seconds` is the wall time of `VM.Start`.
`darwin_node_vm_boot_to_adopt_seconds` starts when that Start has committed
and stops when the guest agent is ready. Warm adopt and process recovery
do not add a cold sample.

| Series | Kind | Labels |
| --- | --- | --- |
| `darwin_node_vm_slots_allocatable` | gauge | none |
| `darwin_node_vm_slots_in_use` | gauge 0/1 | `slot` = `0` or `1` |
| `darwin_node_pods_stage1_pulling` | gauge | none |
| `darwin_node_slot_occupied_seconds_total` | counter | `pod_namespace`, `slot`, `phase` = `boot`, `workload`, or `teardown` |
| `darwin_node_image_cache_lookups_total` | counter | `result` = `hit_snapshot`, `hit_warm`, or `miss_pull` |
| `darwin_node_image_pull_duration_seconds` | histogram | none (existing series) |
| `darwin_node_vm_boot_to_adopt_seconds` | histogram | `mode` = `cold` or `restore` |

`mode=restore` is a legal label and is not emitted. `hit_snapshot` is a
committed cache entry that passed authorize and verify. `hit_warm` is one
sample when a pod adopts a warm VM. `miss_pull` is one sample per
singleflight download, including a download that fails. Joiners of that
flight are not counted again. A cache entry the registry refuses is neither
a hit nor a miss.

Occupied time is attributed to the phase the slot was in at the previous
sample. The first sample is a baseline and adds nothing. Namespace is the
only pod identity on the series. Pod names are not a label. `in_use`
includes warm-pool holders; the occupied counter does not, because those
holders have no namespace.

## Hardware

The condition transitions, the pull-before-slot rule, and the series above
are covered by fake-runtime tests on a virtual clock. A real
Virtualization.framework boot is not covered here. `SnapshotRestored` and
`mode=restore` stay reserved until a restore path exists.
