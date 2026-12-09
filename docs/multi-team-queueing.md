# Multi-team queueing

Two teams share a fleet of darwin-node hosts. Each host has at most two
macOS VMs, advertised as `darwin.node/vm-slot`. Fairness is Kueue quota.
There is no custom scheduler plugin and no scheduler extender. A booted
VM is never preempted.

This page is the reference for [deploy/kueue](../deploy/kueue). It was
checked against Kueue v0.21.0 (30 November 2026). Workload objects are
`kueue.x-k8s.io/v1beta2`. The controller file is
`config.kueue.x-k8s.io/v1beta2`. v0.21.0 removed the v1beta1 CRDs, so
`spec.cohort` is not a field: the cohort is `spec.cohortName`.

API references used for the field names:

- [ClusterQueue, ResourceFlavor, LocalQueue](https://kueue.sigs.k8s.io/docs/reference/kueue.v1beta2/)
- [Configuration](https://kueue.sigs.k8s.io/docs/reference/kueue-config.v1beta2/)
- [Admission fair sharing](https://kueue.sigs.k8s.io/docs/concepts/admission_fair_sharing/)

## Why the quota lives in Kueue

Do not use static CI concurrency caps (a Buildkite concurrency group,
a GitLab resource group, a GitHub runner maximum) as the share. They
cannot see the other team's idle slot. A cap of 1 leaves a slot empty whenever that team is quiet.
A cap of 2 lets both teams submit two pods, and the kube-scheduler then
queues the overflow with no notion of whose turn it is.

A custom scheduler that rebalanced by evicting pods would delete a
booted VM. Kueue admits before the pod can schedule. On a plain pod it
inserts the scheduling gate `kueue.x-k8s.io/admission` and removes the
gate only after the workload has quota. A `batch/v1` Job is suspended
until the same admission. The kube-scheduler then places the pod.
Image preference is the stock ImageLocality score plus the pod
affinity below, not a plugin installed beside the scheduler.

Borrowing is how an idle slot gets used. Each team has a nominal quota.
Unused nominal quota can be borrowed, up to `borrowingLimit`. Nothing
takes a slot back from a VM that is already running. A team that is
under its guarantee waits until the borrowed VM exits, the CI system
cancels it, or `activeDeadlineSeconds` fires. That wait is the first
SLO below. It is the cost of not preempting.

## Install

Install Kueue v0.21.0, then this tree. This tree does not contain the
controller.

```sh
kubectl apply --server-side -f \
  https://github.com/kubernetes-sigs/kueue/releases/download/v0.21.0/manifests.yaml
```

The shipped v0.21.0 configuration enables the `pod` and `batch/job`
integrations. Leave `manageJobsWithoutQueueName` at its default,
false. A pod or Job without `kueue.x-k8s.io/queue-name` is then
invisible to Kueue and can take a slot with no quota. When
`managedJobsNamespaceSelector` is omitted, v0.21.0 defaults it to
every namespace except `kube-system` and `kueue-system`, so `team-a`
and `team-b` are managed. A selector you set yourself still has to
match those namespaces.

Merge [deploy/kueue/base/admission-fair-sharing-config.yaml](../deploy/kueue/base/admission-fair-sharing-config.yaml)
into the running controller file. That file is a fragment, not a
manifest. The install keeps health probes, the webhook, leader
election, and integrations in ConfigMap `kueue-manager-config` in
namespace `kueue-system`, under the key `controller_manager_config.yaml`.
The stock key has `admissionFairSharing` commented out, with a 168h
sample. Replace that commented sample with the block from this tree so
the key appears once. Then restart:

```sh
kubectl -n kueue-system rollout restart deployment/kueue-controller-manager
kubectl apply -k deploy/kueue
```

`kubectl apply -k deploy/kueue` creates the priority classes, the
flavor, and the team-a and team-b namespaces, ClusterQueues, and
LocalQueues. It does not create the sample pod in
`deploy/kueue/examples/`. Applying one team later is
`kubectl apply -k deploy/kueue/overlays/team-a` after the base is
already on the cluster. Copy `overlays/team-a`, rename the namespace,
the ClusterQueue, and the `namespaceSelector`, and add the directory to
the root kustomization. Keep the sum of `nominalQuota` across cohort
`darwin-fleet` equal to the fleet's allocatable `darwin.node/vm-slot`.

`AdmissionFairSharing` is beta and on by default since Kueue v0.15.
Since v0.20, turning that gate off also requires turning off
`AdmissionFairSharingAnchorAtQuotaReservation` in the same
configuration. This reference leaves both gates at their defaults.
For a ClusterQueue in `UsageBasedAdmissionFairSharing`, Kueue counts
usage from quota reservation, including while admission checks are
still pending.

## Priority

| Class | Value | preemptionPolicy |
|---|---:|---|
| `darwin-ci-critical` | 100000 | Never |
| `darwin-ci-default` | 10000 | Never |
| `darwin-ci-background` | 1000 | Never |

None is `globalDefault`. Set `priorityClassName` on the CI pod. Kueue
orders pending workloads by this priority, then by `BestEffortFIFO`:
an older pod that does not fit does not block a later pod of the same
priority that does. A critical pod is admitted before a default pod.
It does not evict one. `withinClusterQueue: Never` is what makes that
true inside the team, so a background VM that already holds the slot
runs until it exits.

## Flavor

`ResourceFlavor` `darwin-macos-slot` selects nodes labeled
`darwin.node/os=macos`. The node has to carry that label or the flavor
matches nothing and the workload stays pending. The flavor also
tolerates the taints a default darwin-node publishes:

- `darwin.node/os=macos:NoSchedule`, which is always on the node
- `darwin.node/macos=true:NoSchedule`, unless `--disable-taint`
- `virtual-kubelet.io/provider=darwin-node:NoSchedule`, unless `--disable-taint`
- `darwin.node/nat-only=true:NoSchedule`, unless `--allow-nat-workloads`

Kueue adds those tolerations to an admitted pod. A toleration for a
taint the node does not have is harmless.

## Quota

The example is one 2-slot fleet (one Mac Mini, or several hosts whose
allocatable slots sum to 2). Both teams use the same template.

| Team | Namespace | ClusterQueue | LocalQueue | nominalQuota | borrowingLimit |
|---|---|---|---|---:|---:|
| team-a | `team-a` | `team-a` | `darwin-ci` | 1 | 1 |
| team-b | `team-b` | `team-b` | `darwin-ci` | 1 | 1 |

`cohortName` is `darwin-fleet`. A cohort here is that shared name. It
is not a Cohort object. `namespaceSelector` matches
`kubernetes.io/metadata.name`, which the API server stamps on the
namespace, so team-a's queue cannot admit a pod from team-b.

`nominalQuota` is the guarantee. `borrowingLimit` is how many extra
slots the team may take from unused nominal quota in the cohort. There
is no `lendingLimit`, so an idle team's whole nominal quota can be
borrowed. A team can hold at most `nominalQuota + borrowingLimit`
slots (2 in the example). When both teams are busy, each gets one.
When one is idle, the other may use both.

Preemption on every ClusterQueue:

```yaml
preemption:
  reclaimWithinCohort: Never
  borrowWithinCohort:
    policy: Never
  withinClusterQueue: Never
```

`reclaimWithinCohort: Never` means a team cannot take back its nominal
slot while a teammate is still using it. `borrowWithinCohort.policy:
Never` means a borrowing workload cannot preempt someone else to make
the borrow fit. Kueue's other fair-sharing mode, `spec.fairSharing` on
the ClusterQueue and `fairSharing.preemptionStrategies` in the
controller file, is left unset. That mode preempts. This fleet uses
admission fair sharing only.

`admissionScope.admissionMode` is `UsageBasedAdmissionFairSharing`.
That orders workloads inside one ClusterQueue by the decayed usage of
their LocalQueue. With a single LocalQueue per team it does not compare
teams; the cohort quotas do. It starts to matter when a team points a
second LocalQueue at the same ClusterQueue (release versus backfill).
`spec.fairSharing.weight` on the example LocalQueue is `"1"`. A weight
of 2 would make Kueue treat that queue as though it had used half as
many resources. Cross-team accounting in the SLO below uses
`nominalQuota`, not this weight.

## Controller fair-sharing config

`usageHalfLifeTime` and `usageSamplingInterval` are set in the fragment
because they have to be explicit. If `usageHalfLifeTime` is omitted it
stays 0s, usage is reset immediately, and admission order ignores
history. That is [Kueue issue 11134](https://github.com/kubernetes-sigs/kueue/issues/11134).
The v0.21.0 types still document 0s as an immediate reset. Sampling
defaults to 5m when omitted; this fleet sets 1m so a slot that changed
hands shows up before the next short job.

```yaml
admissionFairSharing:
  usageHalfLifeTime: "2h"
  usageSamplingInterval: "1m"
  resourceWeights:
    darwin.node/vm-slot: 1
    cpu: 0
    memory: 0
```

The half-life matches the fairness window below. CPU and memory are
weighted 0 so a 12-core VM and a 4-core VM each count as one slot.
Omitted resources would otherwise weigh 1 and dominate the order.

After the restart, the live file should show `2h` and `1m`, not `0s`:

```sh
kubectl -n kueue-system get configmap kueue-manager-config \
  -o jsonpath='{.data.controller_manager_config\.yaml}'
```

## CI

Label the object Kueue admits with `kueue.x-k8s.io/queue-name:
darwin-ci`, in that team's namespace. Request
`darwin.node/vm-slot: "1"` on the macOS container. Set
`priorityClassName` and `restartPolicy: Never` so a finished pod does
not start again and keep the slot. `deploy/kueue/examples/ci-pod.yaml`
is that shape. One runner installation per team, aimed at that team's
namespace.

GitHub Actions Runner Controller creates plain pods. Run one
`AutoscalingRunnerSet` (`actions.github.com/v1alpha1`) per team. Put
the queue label on the runner pod template, `spec.template.metadata.labels`
(the scale-set chart's `template.metadata.labels`). Cap `maxRunners`
at `nominalQuota + borrowingLimit` (2 in the example) and set
`minRunners: 0`. An idle runner pod is a VM, so a minimum above 0
holds slots that Kueue has already handed out.

```yaml
concurrency:
  group: darwin-${{ github.workflow }}-${{ github.ref }}
  cancel-in-progress: true
```

Buildkite's Kubernetes stack creates Jobs. Label the Job
`kueue.x-k8s.io/queue-name: darwin-ci`. Turn on the pipeline setting
`cancel_intermediate_builds` (the Terraform field of that name; the
REST pipeline field is `cancel_running_branch_builds`). That cancels
an older build on the branch when a newer one is created. It is not a
step in `pipeline.yml`.

GitLab's Kubernetes executor creates pods, not Jobs. One runner per
team namespace, with the queue label in `config.toml`:

```toml
[runners.kubernetes]
  namespace = "team-a"
  [runners.kubernetes.pod_labels]
    "kueue.x-k8s.io/queue-name" = "darwin-ci"
```

Mark jobs `interruptible: true` so a newer pipeline can cancel them.
`pod_labels_overwrite_allowed` is the escape hatch when a single
runner must select a different queue via `KUBERNETES_POD_LABELS_*`.
The expression is matched against the whole `key=value` string.

## Deadlines

Recommend `activeDeadlineSeconds` of 5400 (90 minutes) or less on every
pod that requests a slot. A booted VM is not preempted, so a stuck job
holds the slot until the deadline, the CI cancel above, or a delete.
This tree does not install an admission policy. A
`ValidatingAdmissionPolicy` that matches pods requesting
`darwin.node/vm-slot` can require it:

```text
has(object.spec.activeDeadlineSeconds) &&
  object.spec.activeDeadlineSeconds <= 5400
```

Raise the number in that policy if a real job needs longer. Do not
answer that need by turning preemption on.

## SLOs

Alert on two signals.

**Under-quota slot wait.** The p95 time from Workload creation until
the admitted pod is Running, counted only when that team's admitted
`darwin.node/vm-slot` usage was below its `nominalQuota` at creation.
That is the wait preemption-Never produces while a teammate still holds
a borrowed slot. This page does not pick the threshold. A healthy macOS
boot is already minutes, so the threshold has to sit above that.

**Fairness.** Over a rolling 2h window, the same horizon as
`usageHalfLifeTime`, compute Jain's fairness index of
weight-normalized slot-minutes across teams that were backlogged in
the window (they had pending work). Idle teams stay out of the index.
For team `i`, `s_i` is the increase of
`darwin_node_slot_occupied_seconds_total` and `w_i` is that team's
`nominalQuota`. `x_i = s_i / w_i`. With `n` backlogged teams:

```text
J = (sum x_i)^2 / (n * sum x_i^2)
```

Alert when `J` is below 0.90. The counter is not exported yet. Once it
lands it has to be summable per team (namespace or ClusterQueue) or
the index cannot be built. A team that splits nominal quota across
several LocalQueues should split `w_i` by the LocalQueue
`fairSharing.weight` values; the example weight is 1, so the split is
the whole nominal quota.

## Image locality

No custom scheduler plugin. Two stock signals prefer a node that
already has the image, and neither is a hard requirement:

- The kube-scheduler ImageLocality plugin scores `Node.Status.Images`.
  This tree does not write that list.
- A preferred nodeAffinity of weight 100 on
  `cache.darwin.node/img-<sha12>`, where `<sha12>` is the first 12
  hex digits of the image digest. `operator: Exists`. A required
  affinity would refuse a node that has a free slot but not the label.

Pre-pull two or three golden images onto each host so those two
signals agree. The pre-puller is not yet implemented, and the node
does not yet publish `cache.darwin.node/img-<sha12>` or
`Node.Status.Images`. Until both exist, the preference matches nothing
and placement follows quota only. The sample pod shows the affinity
with a stand-in digest so the shape is fixed before that work lands.
