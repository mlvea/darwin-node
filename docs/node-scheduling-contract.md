# Node scheduling contract

darwin-node does not ship a scheduler plugin or extender. Kube-scheduler's
default `ImageLocality` plugin and a cluster Kueue
`UsageBasedAdmissionFairSharing` policy are the sharing mechanisms for a
2-slot Mac. This process only publishes the node fields those mechanisms
read. A booted VM is never preempted from this side.

The fields land on the node object virtual-kubelet already creates and
patches. No new RBAC is required. See [RBAC](#rbac).

## Status.Images

`Node.Status.Images` used to stay nil, so `ImageLocality` scored every
node the same. Each status publish now fills it from the verified image
cache (`<cache>/images/<cache key>`).

An entry is included only when all of these are true:

- `provenance.json` is present (a pull writes it only after the files
  verify)
- `manifestDigest` is `sha256:` plus 64 hex characters
- `image.ref` is the reference that was pulled
- `disk.img` is a regular file, and its size matches `sizes["disk.img"]`
  when that size was recorded

The list is not a re-hash of `disk.img`. Integrity on use stays with the
existing cache check.

For each entry:

| Field | Value |
|---|---|
| `names[0]` | the pulled reference (`image.ref`) |
| `names[1]` | `<repository>@sha256:<manifest digest>`, omitted when it is identical to the pulled reference or the reference does not parse |
| `sizeBytes` | `disk.img` size in bytes |

Ordering is disk size descending, then pull time descending (the
`provenance.json` mtime). The list is capped at 50, which is kubelet's
`nodeStatusMaxImages`. A pull that finishes, or a GC eviction that
deletes the cache directory, shows up on the next status publish. The
provider rebuilds the list from disk on that publish; it does not wait
for process restart.

## Cache labels

The 16 most recently verified manifest digests (same provenance mtime,
newest first, one label per digest) are labeled:

```text
cache.darwin.node/img-<first 12 hex of the sha256 digest> = warm
```

Example: digest `sha256:0123456789abcdef...` publishes
`cache.darwin.node/img-0123456789ab=warm`.

darwin-node deletes a label with that prefix when the digest is no longer
in the verified cache, or when it falls out of the 16. No other label is
added or removed by this pass, including other `cache.darwin.node/` keys
used by cache volumes.

The value `snapshot` is reserved for a future save/restore snapshot pool.
This process never writes it. A label that already has `snapshot` is left
unchanged while that digest is still verified, and is removed once the
digest is gone from the cache.

These labels are a hint. They are not the ImageLocality score.
`Status.Images` is.

## Shape labels

Published on every node, next to the labels that already exist.
`kubernetes.io/os` stays `darwin`.
`feature.node.kubernetes.io/cpu-model.name` stays the existing sanitized
brand (`Apple M4 Pro` → `M4_Pro`). Neither name is renamed.

| Label | Value |
|---|---|
| `darwin.node/os` | `macos` |
| `darwin.node/host-macos-major` | major from `kern.osproductversion`, for example `26` from `26.0.1`. Omitted when the read fails |
| `darwin.node/cpu-model` | `machdep.cpu.brand_string` normalized to a label value, for example `Apple M4 Pro` → `apple-m4-pro`. Omitted when the read fails |
| `darwin.node/slot-capacity` | advertised VM slots, `2` unless `--max-vms` is 1 |
| `darwin.node/slot-memory-gib` | per-slot guest RAM cap in binary GiB. The default cap is 18, so the label is `18` |

The CPU brand and the product version come from sysctl on darwin. Tests
inject both. On a non-darwin build the sysctls are not called successfully,
and `darwin.node/cpu-model` falls back to the host probe's CPU model string
when that string is set.

`darwin.node/os=macos` is also the static NoSchedule taint key. The label
and the taint are different fields. Pods still tolerate the taint; the
label is what a nodeSelector can match.

```yaml
nodeSelector:
  darwin.node/os: macos
  darwin.node/host-macos-major: "26"
  darwin.node/cpu-model: apple-m4-pro
  darwin.node/slot-capacity: "2"
```

## Conditions

Existing conditions are unchanged: `Ready`, `MemoryPressure`,
`DiskPressure`, `PIDPressure`, `NetworkUnavailable`, `VMCapacity`,
`MetalReady`, `GuestRuntime`, and `SupervisorVersionSkew` while a
supervisor wire major does not match.

`VMSlotsHealthy` is new.

| Status | Reason | When |
|---|---|---|
| `True` | `AllSlotsAvailable` | the version-skew cordon is not holding the node |
| `False` | `SlotCordonedVersionSkew` | the existing supervisor version-skew cordon has the node unschedulable |

The condition reuses that cordon. It does not stop or move a VM that is
already booted. An operator uncordon that the skew logic yields to reports
`AllSlotsAvailable` again. Slot exhaustion is still `darwin.node/vm-slot`
and `VMCapacity`, not this condition.

`MemoryPressure` and `DiskPressure` were already published from host used
fractions (above 90%, or `Unknown` when the host probe fails). Two more
signals can set them `True`:

- `MemoryPressure` reason `VMPressureLevel` when
  `kern.memorystatus_vm_pressure_level` is not normal. The sysctl returns
  the userspace dispatch value: `1` normal, `2` warning, `4` critical.
  Warning and critical set the condition. A failed host probe still forces
  `Unknown` and ignores this reading.
- `DiskPressure` reason `ImageCacheWatermark` when `statfs` on the image
  cache filesystem reports used/total at or above `imageGCHigh`
  (default 85, the same threshold image GC uses). A used fraction above
  90% on the host probe still sets reason `DiskPressure` when the cache
  filesystem is under the watermark.

Both reads sit behind small functions the status provider calls. Linux
tests inject them. The darwin sysctls are `machdep.cpu.brand_string`,
`kern.osproductversion`, and `kern.memorystatus_vm_pressure_level`.

## RBAC

Nothing new in the Helm chart.

Virtual-kubelet copies labels and status off the node object this provider
already fills (`ConfigureNode` and the status notifier) and strategic-merge
patches the node. That patch is the existing `nodes` / `nodes/status`
update. The default identity is `system:node:<name>` in `system:nodes`;
the Node authorizer and NodeRestriction allow that identity to update its
own node status and ordinary labels. `darwin.node/*` and
`cache.darwin.node/img-*` are not restricted prefixes.

The ServiceAccount identity already has `nodes` `get/list/watch/create/update/patch`
and `nodes/status` `update/patch`, which covers this patch. The skew cordon
still patches the node object itself, as before.

## What stays outside this process

- Fairness across teams is Kueue `UsageBasedAdmissionFairSharing`,
  non-preempting. This repo does not install that policy.
- `ImageLocality` is the in-tree kube-scheduler plugin. There is no
  scheduler extender and no webhook that picks a node.
- The `snapshot` label value is not implemented.
