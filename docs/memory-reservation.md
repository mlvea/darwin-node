# Memory reservation

The Mac Mini this node is built for has 48 GiB of RAM and two VM slots. The defaults keep 12 GiB for the OS and kube-reserved, and give each slot at most 18 GiB:

```
12 GiB + 2 × 18 GiB = 48 GiB
```

## What Kubernetes sees

Node capacity memory is the physical host RAM. Allocatable memory is capacity minus `--reserved-memory`. On a 48 GiB host with the default reservation, allocatable memory is 36 GiB. The per-slot cap is not subtracted again: two 18 GiB guests are the whole allocatable.

## Admission

CreatePod reads container 0's memory request. An empty request is 4 GiB. The floor is 512 MiB. Sidecar requests share that one guest; they do not add host RAM. `engine.VMResources` sizes the VM from container 0 only.

A request above `--slot-memory-cap` is rejected with reason `VMBudgetExceeded` before the allocatable check. 20 GiB is over the default cap even though it is under 36 GiB allocatable. The allocatable comparison that runs after the cap still sums every container's memory request, including sidecars, the same way the one-VM budget already did. A large sidecar request can fail that later check without changing the guest size.

## Flags and environment

| Flag | Environment | Default |
| --- | --- | --- |
| `--reserved-memory` | `DARWIN_NODE_RESERVED_MEMORY` | `12Gi` |
| `--slot-memory-cap` | `DARWIN_NODE_SLOT_MEMORY_CAP` | `18Gi` |

The slot cap must be positive. An explicit zero is rejected.

Precedence matches the rest of the process: defaults, then environment, then an explicit flag.

## Physical RAM

On darwin, startup reads `hw.memsize` and refuses to start when `reserved + 2 × slot cap` is greater than that value. Equality is allowed. The `2` is the two VM slots, not `--max-vms`.

Hosts smaller than 48 GiB must lower one or both values. A process that cannot read physical RAM (non-darwin) skips the comparison.
