# Run-to-completion admission

darwin-node runs at most two macOS VMs on a host. A VM cannot be restarted
in place, so a pod is admitted only when it is a run-to-completion job.
`CreatePod` rejects anything else before an image pull or a slot claim.
The pod is stored `Failed` with the reason below, and a Warning event is
recorded.

The active-deadline ceiling (`--max-active-deadline`, default 90 minutes)
still applies to pods that pass this contract.

## Allowed

| Shape | Why |
| --- | --- |
| `restartPolicy: Never` | The VM runs once. |
| No owner, or every owner is `batch/Job`, `argoproj.io/Workflow`, `tekton.dev/TaskRun`, or `actions.github.com/EphemeralRunner` | These controllers run a pod to completion. A CronJob pod is owned by its Job, so it is allowed. |
| One container | That container is the macOS VM. |
| `exec` liveness and startup probes | They run in the guest. |

An empty `restartPolicy` is not `Never`. Kubernetes defaults it to `Always`.

## Rejected

| Shape | Reason |
| --- | --- |
| `restartPolicy` other than `Never`, including empty | `RestartPolicyNotNever` |
| `Deployment`, `ReplicaSet`, `StatefulSet`, `DaemonSet`, or any other owner | `DisallowedOwner` |
| A second container, an init container, or an ephemeral container | `SidecarUnsupported` |
| `readinessProbe` | `ReadinessProbeUnsupported` |
| `hostPort` | `HostPortUnsupported` |
| `livenessProbe` or `startupProbe` using `httpGet`, `tcpSocket`, or `grpc` | `HostProbeUnsupported` |
| `hostNetwork`, `hostPID`, or `hostIPC` | `UnsupportedPodField` |

Host sidecars are not started. The Docker sidecar runtime is not used.

## Job example

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: macos-build
spec:
  backoffLimit: 2
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: macos
          image: registry.example.com/macos:15
          command: ["/usr/bin/true"]
          resources:
            requests:
              cpu: "2"
              memory: 4Gi
```

A Workflow, TaskRun, or EphemeralRunner uses the same pod template:
`restartPolicy: Never` and one macOS container.

## Retry an infrastructure failure

A Virtualization.framework start failure, a lost VM supervisor, a VM that
stops without a guest exit, a host reboot, or a host drain sets the
`DisruptionTarget` condition to `True`. A Job `podFailurePolicy` rule on
that condition retries the pod without counting a user failure:

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: macos-build
spec:
  backoffLimit: 2
  podFailurePolicy:
    rules:
      - action: Ignore
        onPodConditions:
          - type: DisruptionTarget
            status: "True"
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: macos
          image: registry.example.com/macos:15
```

A non-zero guest exit does not set `DisruptionTarget`. That failure counts
toward `backoffLimit`.
