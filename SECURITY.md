# Security

Treat `darwin-node` like a kubelet: it is privileged, it creates VMs,
and it serves exec/logs.

This tree is **alpha**. The implementation is largely agent-written and
still needs review and hardware soak. Assume bugs, including in
fail-closed paths. Prefer `--runtime=fake` and isolated hosts until
that work lands. The software is provided AS IS, without warranty;
see [LICENSE](LICENSE).

## Report a vulnerability

Please **do not** open a public issue for exploitable bugs. Report them
through GitHub private vulnerability reporting, which is the only
channel: on https://github.com/mlvea/darwin-node open the **Security**
tab and choose **Report a vulnerability**.

## Defaults that matter

- Cluster mode **will not start** without a kubelet TLS cert/key
  (`APISERVER_CERT_LOCATION` / `APISERVER_KEY_LOCATION`) and a client CA
  (`APISERVER_CA_CERT_LOCATION`). The kubelet HTTP server defaults to
  `127.0.0.1:10250`.
- Authenticate the process as `system:node:<nodename>` in group
  `system:nodes` so the Node authorizer and NodeRestriction apply.
  The chart default does not grant cluster-wide Secret, ConfigMap, or
  pod delete. See [docs/security.md](docs/security.md).
- `--rotate-client-certificates` (default off, with
  `DARWIN_NODE_ROTATE_CLIENT_CERTIFICATES`) is the opt-in that makes
  the process `system:node:<nodename>` in `system:nodes`, so
  NodeRestriction and the Node authorizer can apply. The ServiceAccount
  kubeconfig remains the default: with the rotation flags off, the
  process still loads `--kubeconfig` once.
  `--rotate-server-certificates`, `--bootstrap-kubeconfig`, and
  `--cert-dir` are the other opt-in knobs
  (`DARWIN_NODE_ROTATE_SERVER_CERTIFICATES`,
  `DARWIN_NODE_BOOTSTRAP_KUBECONFIG`, `DARWIN_NODE_CERT_DIR`).
  darwin-node does not approve CertificateSigningRequests. An approver
  outside the process has to sign them. See
  [docs/node-certificates.md](docs/node-certificates.md).
- The guest agent is reached only over vsock. The plaintext TCP
  fallback is gone: `--agent-tcp-fallback`, `--listen`, and
  `DARWIN_NODE_AGENT_TCP_FALLBACK` do nothing. The pod token is not
  sent on a TCP socket. Over the shared NAT the other VM could read
  or stall that connection.
- Treat the guest as hostile root. Workload exit codes are clamped to
  0..255 before they are stored (a guest can still report 0). Guest
  text written into PodStatus or events is truncated to 1024 printable
  UTF-8 characters. Control frames are capped at 64 KiB; a larger
  frame, or JSON nested deeper than 32, closes the session. Stream
  and materialize frames keep the 16 MiB cap.
- Guest-reported CPU and memory are untrusted telemetry for
  `kubectl top`. They are not a scheduling input. An agent that does
  not advertise the `metrics` capability is not asked, and the metrics
  API falls back to the VM's configured size.
- SSH fallback is **off** and never uses password auth.
- `hostPath` is **denied** unless `--allowed-host-paths` is set. `/`
  is never shared. A symlink is resolved again when the path is handed
  to Docker, and a target outside the allowlist is rejected.
- Sidecar probes dial the container's own address. An empty host is not
  the node's loopback, and probe events do not include response bodies.
- Sidecars run on a per-pod Docker network with `no-new-privileges`.
  `allowPrivilegeEscalation: true`, `runAsNonRoot` without an explicit
  non-zero `runAsUser`, and `docker.sock` are rejected on that path
  before a VM slot is taken. `CreatePod` rejects `privileged`, added
  capabilities, `hostNetwork`, `hostPID`, `hostIPC`, a `seccompProfile`
  other than unset or `RuntimeDefault`, `appArmorProfile`,
  `seLinuxOptions`, and `procMount: Unmasked` as `Failed` with reason
  `UnsupportedPodField` and a Warning event, before a slot is taken.
  `volumeDevices` and volume sources other than `emptyDir`, `secret`,
  `configMap`, `downwardAPI`, allowlisted `hostPath`, and `projected`
  (`serviceAccountToken`, `secret`, `configMap`, `downwardAPI`) are
  `UnsupportedVolume`. `restartPolicy` `Never`, `OnFailure`, and
  `Always` are admitted. `Always` restarts the guest process inside the
  same VM and still uses one slot. `UpdatePod` does not run the check
  again. Legacy seccomp and AppArmor annotations are not read. See
  [docs/admission.md](docs/admission.md). The optional cluster policy
  is `deploy/admission/validatingadmissionpolicy.yaml`
  (`failurePolicy: Fail`), applied on its own or by Helm when
  `admission.podProfilePolicy.enabled` is true. It has not been applied
  to a live API server.
- Image cache directories are `0700`.
- Explicit flags win over `DARWIN_NODE_*` environment variables. The
  stock launchd plist sets `--listen-address`. That flag is the kubelet
  bind address. `DARWIN_NODE_LISTEN_ADDRESS` applies only when the flag
  is omitted. A value the process cannot parse is an error at startup,
  before `--help`.
- Named caches are read-only unless `--cache-writers`
  (`DARWIN_NODE_CACHE_WRITERS`, default empty) names the pod's namespace
  or `namespace/serviceaccount` and the pod sets
  `cache-write.darwin.node/<name>: "true"`. The store is replaced only
  after exit 0, by cloning to a temporary directory and renaming it
  into place. A write annotation outside the list emits `CacheReadOnly`
  and the share stays read-only. A graceful delete of a pod that is
  still running does not replace the cache. See
  [docs/cache-volumes.md](docs/cache-volumes.md). Confirming that a
  booted guest cannot write through the read-only virtio-fs mount is
  hardware-pending.
- `kubectl attach` returns an error and does not start a shell. Use
  `kubectl exec` or `kubectl logs -f`.
- hostPort listeners and spliced connections close when the pod is
  deleted or fails. There is no flag for that lifecycle.
- A warm VM adopted by a pod gets a fresh agent token. The pod's own
  pull credentials are checked again before that adoption when a
  committed image cache exists. See [docs/security.md](docs/security.md).
- `--vm-supervisor` defaults to `off`, and it stays off until the Mac
  Mini fd, App Nap, and `kickstart -k` checks pass. With it on, the run
  directory (mode `0700`) and a same-uid peer check on the slot socket
  are the local trust boundary. The supervisor does not parse the guest
  protocol. The adapter calls `supervisor.Adopt` on first attach and
  on `Recover`. Engine startup calls that `Recover`: a live supervisor
  matching `cache/pods/<uid>` is reattached as `Running` (slot held,
  disk and agent token kept, guest redialed, no new VM). A lease
  without `host_boot_id` and `supervisor_proc_start` is rejected on
  re-adopt, and that pid is not signalled. That fence is unchanged: on
  the same boot it still rejects a PID another process reused. The
  started ledger `cache/pods/<uid>/started` is mode 0600 in the existing
  pod cache. It records `kern.boottime` and `host_boot_id`. Writing it
  adds no privilege. The VM boot UUID and the
  socket handshake are unchanged. A dead supervisor on this boot keeps
  the node-restart settlement. A recorded host reboot settles
  `restartPolicy: Never` as `HostRebooted` without dialing and without
  waiting on the dead-man. The slot is not acquired. `Always` and
  `OnFailure` keep the one-restart credit and boot again. A ledger with
  no boot identity stays on `NodeRestarted`. See
  [docs/host-reboot.md](docs/host-reboot.md). A supervisor lost at runtime is reason and
  message `supervisor lost`, with no replacement boot. A supervisor
  the agent spawns (`--vm-supervisor-spawn=subprocess`) appends stdout
  and stderr to `<run dir>/slot-N.supervisor.log` (mode 0600), and
  stdin is `/dev/null`. The node plist sets `AbandonProcessGroup` and
  `ProcessType` `Interactive`. Kubelet TLS and the guest handshake are
  unchanged while the flag is off. A wire-major mismatch does not stop
  the VM; the node is cordoned for the hold. It is made schedulable
  again only while `darwin-node.io/cordoned-by=supervisor-skew` is
  still set, so an operator cordon is left in place. The write is a
  JSON patch of the Node object, not `nodes/status`. The chart
  ServiceAccount (0.3.1) grants `patch` and `update` on `nodes` for
  that write; the default `node` identity renders no role. On
  Kubernetes 1.32 and 1.35 the Node authorizer allows the same patch for
  `system:node:<nodename>`. A role that can only patch `nodes/status`
  denies it, and a denied patch leaves a new cordon unset and an
  existing one in place. With `--rotate-client-certificates` the
  process does not call `SetSkewNodeClient`, so a hold does not clear
  an operator cordon or a previous skew cordon. See
  [docs/vm-supervisor.md](docs/vm-supervisor.md),
  [docs/vm-supervisor-recovery.md](docs/vm-supervisor-recovery.md),
  [docs/vm-supervisor-versioning.md](docs/vm-supervisor-versioning.md), and
  [docs/vm-supervisor-hardening.md](docs/vm-supervisor-hardening.md).
- Guest `Adopt` does not trust the guest. The host checks the proof and
  rejects a sample this engine has already accepted (1024 remembered,
  then the oldest is dropped). `Adopt` does not rotate the ECID.
  `DARWIN_NODE_ALLOW_LEGACY_GUEST` defaults off and weakens only the
  missing-method case, for `Adopt` and for `EphemeralKeychain`.
  `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM` is for the
  SimVZ child, not a VM image. An image whose agent predates `Adopt`
  or `EphemeralKeychain` fails every pod until it is rebuilt, unless
  that legacy variable is set. Each pod otherwise gets a fresh user
  keychain with a guest-drawn password. Golden login keychains are
  hidden. The System keychain is untouched. See
  [docs/guest-adopt.md](docs/guest-adopt.md),
  [docs/guest-keychain.md](docs/guest-keychain.md), and
  [docs/security.md](docs/security.md).
- Cold boot mints a fresh Mac machine identifier and a private NVRAM
  clone. Image `machineIdData` is left unused. A missing, empty, or
  symlink golden aux fails closed. There is no vmgenid on restore.
  See [docs/vm-identity.md](docs/vm-identity.md).
- Pod `disk.img` and `aux.img` are cloned one file at a time into a
  mode-0700 directory. A symlink or directory source is refused. On
  darwin, `clonefile` `ENOTSUP` returns an error that says a full copy
  was refused. Non-darwin byte-copies through `internal/clonefile.File`.
  A failure removes the directory that call created. See
  [docs/pod-disk-clone.md](docs/pod-disk-clone.md).
- Every darwin/arm64 vz VM copies guest serial output to
  `<cache>/pods/<uid>/serial.log` (mode 0600, one rotated generation
  `serial.log.1` at 16 MiB, also mode 0600). Those bytes are guest
  console output on the host disk. `--serial-console` remains the
  separate interactive port for `darwin-node console`. `Stop` waits at
  most 2 seconds for the copy, then closes the read end. Confirming
  that a real guest's firmware or kernel bytes land in the file is
  hardware-pending. See
  [docs/HARDWARE_VALIDATION.md](docs/HARDWARE_VALIDATION.md).
- `--vz-trace-out` (`DARWIN_NODE_VZ_TRACE_OUT`) is off unless set. The
  JSONL file is mode 0600 and opened exclusively. The guest agent token
  is replaced with `[redacted]`. A failed open fails `Create`. A later
  write error does not fail `Start` or `Stop`. The recorder appends
  `completion_handler` after the `state_change` notifications this
  process drained and leaves `order` unset. See
  [docs/vz-trace.md](docs/vz-trace.md).
- The default host reservation is `12Gi` (`--reserved-memory`,
  previously `4Gi`) and the per-slot guest cap is `18Gi`
  (`--slot-memory-cap`). On darwin the process refuses to start when
  reserved memory plus twice the slot cap exceeds `hw.memsize`.
  Equality is allowed. That check adds no privilege. A host smaller
  than 48Gi has to lower one or both values. See
  [docs/memory-reservation.md](docs/memory-reservation.md).
- `--image-policy` (`DARWIN_NODE_IMAGE_POLICY`) is off when empty.
  With a policy file, repositories marked `verify` require a keyed
  cosign signature over the resolved manifest before layers are
  downloaded. Keyless signing, Fulcio, and Rekor are not used. A
  missing or bad signature fails the pod `ImageSignatureInvalid`. A
  rule that refuses the reference fails it `ImagePolicyDenied`. See
  [docs/image-policy.md](docs/image-policy.md).
- The node always publishes `darwin.node/os=macos:NoSchedule`, including
  with `--disable-taint`. The label stays `kubernetes.io/os=darwin`.
  Container 0 is admitted by repository name. A custom name needs
  `darwin.node/disk-image: "true"`. The pull still requires a darwin-node
  or Agoda disk layer, or a layer titled `disk.img`. See
  [docs/admission.md](docs/admission.md).
- v1 pods are egress-only. There is no cluster-routable pod IP, and the
  pod is not a Service backend. When a Service selector matches a pod
  on this node, or a NetworkPolicy with a non-empty ingress rule
  selects one, the agent records Warning `EgressOnlyNodeV1` with
  message `darwin-node v1 pods are egress-only and cannot serve as Service ingress backends`.
  The pod is still admitted. The same pod and object are not warned
  again until the match disappears and returns. With
  `--vm-network=userspace` the agent compiles a `NetPolicySnapshot` and
  pushes it on `ctrl.sock` after `StartVM`'s adopt, on recover and
  re-adopt, and when the hash changes. The gateway applies `Policy`
  and `Cluster` under one lock. The compiler starts only in that mode,
  and only when a list of pods, namespaces, services, nodes,
  endpointslices, and network policies is allowed. `Forbidden` or
  `Unauthorized` emits `NetPolicyRBAC` once and leaves gateways on the
  built-in default deny. A supervisor that omits capability `netpolicy`
  fails closed. A new pod is `Failed` with reason
  `UserspaceNetPolicyUnsupported` before `StartVM`: no VM is booted,
  the slot is released, the node is not cordoned, and the pod does not
  stay `Pending` with reason `BackOff`. A VM already running is held
  without `StopVM` and the node is cordoned `SupervisorVersionSkew` /
  `UserspaceNetPolicyUnsupported`. A snapshot push that fails for any
  other reason, after `StartVM`, stops the VM and the engine retries
  the boot. NAT does not compile, push, or check the capability. See
  [docs/netpolicy-push.md](docs/netpolicy-push.md).
- `--vm-network` defaults to `nat` (`VZNATNetworkDeviceAttachment`).
  `--vm-network=userspace` or `DARWIN_NODE_VM_NETWORK=userspace` runs a
  per-slot gVisor egress gateway inside that slot's
  `darwin-node --role=supervisor`. `CheckStartup` requires
  `--vm-supervisor=on` on the agent role. That is the only rejected
  combination. The supervisor role accepts `userspace` on its own.
  `--vm-network` is not `--network-mode` or `DARWIN_NODE_NETWORK_MODE`.
  DHCP offers `100.64.0.2`. Gateway and DNS are `100.64.0.1`. ICMP is
  not forwarded. IPv4 fragments are dropped. Hard denies, which an
  allow CIDR does not lift, are loopback (`127.0.0.0/8`, `::1`),
  `0.0.0.0/8`, `::`, every address on a host interface on every port
  (this covers `:10250`, `:22`, and `:5900` on those addresses), and
  `100.64.0.1` except UDP/67, UDP/53, and TCP/53. Private ranges,
  link-local (`169.254.0.0/16`, including `169.254.169.254`, and
  `fe80::/10`), and multicast are denied unless an allow CIDR contains
  the address. Each slot caps conntrack at 4096 entries, taken before
  the TCP handshake finishes. UDP idle is 60s. A TCP handshake that
  does not finish in 30s is reset. The node agent receives a dup of
  the NIC descriptor on the existing attach message and must not read
  it while the gateway runs. A read would steal datagrams from the
  gateway, and the agent process holds kubelet credentials.
  `deploy/launchd/io.darwin-node.node.plist` passes `--vm-network`
  `nat`. Change that string to `userspace` and also set
  `--vm-supervisor=on` plus a run directory. Do not set
  `DARWIN_NODE_VM_NETWORK` in that plist while the flag is present: an
  explicit flag wins. The historical slot plists also pass `nat`. Do
  not install them. A supervised agent removes those jobs.
  `hack/dev-standalone.sh` passes `--vm-network=nat`. The agent appends
  `--vm-network=userspace` only when it spawns a supervisor with
  userspace on, because launchd does not inherit the agent environment.
  On `nat` that command does not append the flag. The Helm chart does
  not run the agent and renders no process arguments, so there is no
  value for this flag. See
  [docs/vm-network-opt-in.md](docs/vm-network-opt-in.md). Building
  requires Go 1.26.3. gVisor
  (`gvisor.dev/gvisor`) is Apache-2.0 and is recorded in
  [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES). Linux tests apply a
  pushed snapshot on a fake guest. They do not attach
  `VZFileHandleNetworkDeviceAttachment`. Hardware-gate stage 3 does
  not score snapshot enforcement. Neither has been run on a Mac Mini.
  Leave the default at NAT until those checks pass. See
  [docs/egress-gateway.md](docs/egress-gateway.md).
- The chart grants get, list, and watch on `pods`, `services`,
  `namespaces`, `endpointslices` (`discovery.k8s.io`), and
  `networkpolicies` (`networking.k8s.io`), and list and watch on
  `nodes` beside get, create, update, and patch, only when
  `rbac.identity=serviceaccount`. The compiler uses those reads only
  for `--vm-network=userspace`. The default `rbac.identity=node`
  renders no Role and does not receive those rules. See
  [docs/security.md](docs/security.md).
- Hardware-gate stage 3 scores `TestHW_MultiTenantNetworkIsolation`
  from JSON: ARP spoof of the neighbour and the gateway, dials to
  `127.0.0.1:10250`, the host on `:10250`, `:22`, and `:5900`,
  `169.254.169.254:80`, and the other slot, a 256-MAC DHCP exhaustion
  loop, DNS rebinding into `127.0.0.0/8` and `10.0.0.0/8`, public
  HTTPS in both slots, and more than 300 sequential boots that each
  received an address. The darwin test skips unless the host is Apple
  silicon, `DARWIN_NODE_USERSPACE_GATEWAY` is `1` or `true`, and
  `DARWIN_NODE_HW_GATE_NET_RESULT` is set.
  `DARWIN_NODE_HW_GATE_EXECUTE=1` without a result refuses to pass.
  With the gateway variable unset the test skips even when execute is
  set. `./scripts/hw-gate.sh --stage 3` exits 1 when that test fails.
  A skip continues into the older stage 3 skeletons, which still skip,
  so the script exits 2. The scorecard does not cover snapshot
  enforcement on a real `VZFileHandleNetworkDeviceAttachment`. Nothing
  in this stage has run on a Mac Mini.
  See [docs/hardware-gate.md](docs/hardware-gate.md) and
  [docs/HARDWARE_VALIDATION.md](docs/HARDWARE_VALIDATION.md).

Operational notes: [docs/security.md](docs/security.md).
