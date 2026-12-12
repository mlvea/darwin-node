# Security notes

## Host agent

- Runs privileged enough to create VMs. Treat the binary like a kubelet.
- Entitlements: `com.apple.security.virtualization` (required),
  `com.apple.vm.networking` (bridged only), network client/server.
- Codesign every build you run. Unsigned VZ processes fail at VM start.
- The host-config fingerprint (`darwin.node/config-hash`, condition
  `HostConfigCurrent`) covers reconcilable host state and excludes node
  name, serial, addresses, certificates, tokens, and pull secrets. See
  [host-config-fingerprint.md](host-config-fingerprint.md).
- Cluster mode will not start a plaintext kubelet HTTP server. Set
  `APISERVER_CERT_LOCATION` and `APISERVER_KEY_LOCATION` (server cert/key).
  `--standalone` does not serve exec/logs and does not need those files.
  The process re-reads that pair on each handshake when the file mtime
  or size changes. A replacement that does not parse is ignored and the
  last good pair stays in use. Replacing the files does not require a
  restart. There is no CSR bootstrap.
- The kubeconfig client credential is loaded once. Rotating it is a
  process restart. See [kubeconfig-rotation.md](kubeconfig-rotation.md).
- Cluster mode will not start without `APISERVER_CA_CERT_LOCATION`.
  That file is the client-certificate CA. The kubelet HTTP server verifies
  any client certificate that is presented (`tls.VerifyClientCertIfGiven`)
  and wraps its handler with TokenReview + SubjectAccessReview
  (`nodeutil.WebhookAuth`). A connection with no client certificate still
  completes the TLS handshake, so a bearer token can be reviewed.
  Anonymous callers receive 401 from the handler. There is no separate
  `--authentication-token-webhook` flag; the client CA is what turns
  webhook auth on. There is no flag that installs anonymous auth.
  `--standalone` is the path that does not serve this API.
- The process watches that file. Replacing it (atomic rename or
  rewrite) updates the handshake's client CA pool and the webhook
  authenticator's verify options without a restart. An empty or
  unparsable replacement is ignored and the last good bundle stays
  loaded. A missing or unparsable file at startup still refuses to
  boot; it does not install `NoAuth`.
- A certificate signed by that CA authenticates as its subject CommonName.
  When a verified client certificate is present, the handler uses that
  identity and does not also consult a bearer token. Bearer TokenReview
  runs for requests that present no client certificate.
- The node identity must be allowed to `create` `tokenreviews`
  (`authentication.k8s.io`) and `subjectaccessreviews`
  (`authorization.k8s.io`). The Node authorizer grants those creates
  to `system:nodes`. The chart's ServiceAccount ClusterRole grants them
  only when `rbac.identity=serviceaccount`. Callers need their own RBAC
  on the node subresource they use (`nodes/log`, `nodes/proxy`,
  `nodes/stats`, or `nodes/metrics`) for this node's name.
- `--listen-address` defaults to `127.0.0.1` (port `KUBELET_PORT`, default
  `10250`). `kubectl logs` and `kubectl exec` from a remote API server
  need this set to the address that server dials, which is the node's
  InternalIP. `0.0.0.0` or an empty value binds every interface. Use that
  only when every interface on the Mac is trusted. `DARWIN_NODE_LISTEN_ADDRESS`
  applies when `--listen-address` is omitted. An explicit flag wins,
  including the `--listen-address` in the stock launchd plist. A value
  `MergeEnv` cannot parse is an error before that flag is read.
- Every darwin/arm64 vz VM copies guest serial output to
  `<cache>/pods/<uid>/serial.log` (mode 0600). One rotated generation,
  `serial.log.1`, is kept at 16 MiB and is also mode 0600. Those bytes
  are guest console output on the host disk. `--serial-console` remains
  the interactive port for `darwin-node console`. `Stop` waits at most
  2 seconds for the copy, then closes the read end. Confirming firmware
  or kernel bytes from a real guest is hardware-pending. See
  [HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md).
- `--vz-trace-out` (`DARWIN_NODE_VZ_TRACE_OUT`) is off unless set. The
  file is mode 0600 and opened with `O_EXCL`. The guest agent token is
  replaced with `[redacted]`. A failed open fails `Create`. A later
  write error does not fail `Start` or `Stop`. The recorder appends
  `completion_handler` after the `state_change` notifications this
  process drained and leaves `order` unset. See
  [vz-trace.md](vz-trace.md).
- Pod overlay directories are mode 0700. `disk.img` and `aux.img` are
  cloned one file at a time. A symlink or directory source is refused.
  On darwin, `clonefile` `ENOTSUP` returns an error that says a full
  copy was refused. See [pod-disk-clone.md](pod-disk-clone.md).

## Guest egress

v1 pods are egress-only. A pod on this node has no cluster-routable
address and is not a Service backend. When a Service selector matches
one, or a NetworkPolicy with a non-empty ingress rule selects one, the
agent records a Warning. Reason `EgressOnlyNodeV1`. Message
`darwin-node v1 pods are egress-only and cannot serve as Service ingress backends`.
The related object is that Service or NetworkPolicy. The pod is still
admitted. The same pair is not warned again until the match disappears
and returns. A policy that only isolates ingress, with
`policyTypes: [Ingress]` and an empty `ingress` list, does not warn.

`pkg/netpolicy` compiles a versioned `NetPolicySnapshot` for one pod
(cluster DNS records, ready EndpointSlice backends, and egress allows
from NetworkPolicy). The compiler and the push run only when
`--vm-network=userspace`. Before the compiler starts, the agent lists
pods, namespaces, services, nodes, endpointslices, and network
policies with `limit=1`. `Forbidden` or `Unauthorized` is logged once,
recorded as event `NetPolicyRBAC`, and the compiler is not started.
The process keeps running. Userspace gateways then stay on the
built-in default deny: cluster and private ranges stay refused, and
`*.svc.cluster.local` is NXDOMAIN. Any other probe error is logged
and the compiler still starts. NAT mode does not compile, push, or
check capability `netpolicy`.

The agent pushes each snapshot on `ctrl.sock` (`push_net_policy`)
after `StartVM`, on that start's adopt; on `Recover` and re-adopt,
which is the agent's reconnect to a supervisor that is still running;
and whenever the compiler emits a new hash. `ApplySnapshot` replaces
`Policy` and `Cluster` under one admission lock, then closes the host
socket of any tracked flow the new snapshot disallows. Hard denies
still win. A supervisor that does not advertise `netpolicy` fails
closed. A new pod is `Failed` with reason
`UserspaceNetPolicyUnsupported` before `StartVM`: no VM is booted, the
slot is released, the node is not cordoned, and the pod does not stay
`Pending` with reason `BackOff`. A VM that is already running is held
without `StopVM` until that supervisor exits, and the node is cordoned
`SupervisorVersionSkew` / `UserspaceNetPolicyUnsupported`. A
wire-major mismatch is decided first and keeps reason
`WireMajorMismatch`. A snapshot push that fails for any other reason,
after `StartVM`, stops the VM and the engine retries the boot
(`Pending` / `BackOff`). That retry is still open. Detail:
[network-policy-snapshot.md](network-policy-snapshot.md) and
[netpolicy-push.md](netpolicy-push.md).

`--vm-network` defaults to `nat`, which keeps
`VZNATNetworkDeviceAttachment` on the in-process runtime.
`--vm-network=userspace` or `DARWIN_NODE_VM_NETWORK=userspace` terminates
each slot's `SOCK_DGRAM` socketpair inside that slot's
`darwin-node --role=supervisor`. The stack is gVisor
(`gvisor.dev/gvisor`, Apache-2.0, recorded by `make licenses` in
`THIRD_PARTY_NOTICES`). `CheckStartup` requires `--vm-supervisor=on` on
the agent role for `userspace`. That is the only rejected combination.
The supervisor
process accepts the flag on its own. The agent appends
`--vm-network=userspace` when it spawns that supervisor, because
launchd does not inherit the agent environment. On `nat` the spawn
command does not append the flag. `io.darwin-node.node.plist` passes
`--vm-network` `nat` beside `--listen-address`. Change that string to
`userspace` and also set `--vm-supervisor=on` plus a run directory.
Do not set `DARWIN_NODE_VM_NETWORK` in that plist while the flag is
present. `--vm-network` is not `--network-mode` or
`DARWIN_NODE_NETWORK_MODE`. The historical slot plists also pass
`--vm-network` `nat`. Do not install them. A supervised agent removes
those jobs. `hack/dev-standalone.sh` passes `--vm-network=nat`. The
Helm chart does not run the agent and renders no process arguments,
so there is no value for this flag. See
[vm-network-opt-in.md](vm-network-opt-in.md).

The guest lease is `100.64.0.2`. Gateway and DNS are `100.64.0.1`.
ICMP is not forwarded. IPv4 fragments are dropped. Frames that are not
IPv4 or ARP are dropped. Hard denies, which an allow CIDR does not
lift, are `127.0.0.0/8`, `0.0.0.0/8`, `::1`, `::`, every address
currently assigned to a host interface on every port (this covers
`:10250`, `:22`, and `:5900` when they are bound on a host address),
and `100.64.0.1` except UDP/67, UDP/53, and TCP/53. Before the first
snapshot, these ranges are denied unless an allow CIDR contains the
address: `10.0.0.0/8`,
`172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `169.254.0.0/16`
(including the instance metadata address `169.254.169.254`),
`fe80::/10`, and multicast. A pushed snapshot replaces that allow
decision. `allow-public` permits destinations outside `denied_cidrs`,
and a service VIP even when the ClusterIP is private. `deny` permits
only an explicit rule, and an explicit rule wins over `denied_cidrs`.
Hard denies are unchanged. Each slot defaults to 4096 conntrack
entries. The cap is taken before the TCP handshake finishes. UDP idle
is 60s. A TCP handshake that does not finish in 30s is reset.

The node agent still receives a dup of the NIC descriptor on the
existing attach message. It must not read that descriptor while the
gateway is running. A read would take datagrams away from the gateway.
The agent holds kubelet credentials, so guest Ethernet is parsed only
in the supervisor. With `--vm-supervisor=on` and `--vm-network` left at
`nat`, the supervisor attaches the file-handle NIC and does not start
the gateway, so that guest has no host network.

Linux tests drive a fake guest over a socketpair and apply a pushed
snapshot there. They do not attach
`VZFileHandleNetworkDeviceAttachment`. Hardware-gate stage 3 scores
isolation JSON and does not score snapshot enforcement. Neither has
been run on a Mac Mini. Leave the default at NAT until the checks in
[egress-gateway.md](egress-gateway.md) pass. Building this tree
requires Go 1.26.3 (`go 1.26.3` in `go.mod`).

Hardware-gate stage 3 scores `TestHW_MultiTenantNetworkIsolation` from
JSON produced outside the test: ARP spoof of the neighbour and the
gateway, dials to `127.0.0.1:10250`, `<HostIP>:10250`, `<HostIP>:22`,
`<HostIP>:5900`, `169.254.169.254:80`, and the other slot, a 256-MAC
DHCP loop that must receive no lease, DNS rebinding into `127.0.0.0/8`
and `10.0.0.0/8`, public HTTPS in both slots, and more than 300
sequential boots that each received an address. The test skips unless
the host is `darwin/arm64`, `DARWIN_NODE_USERSPACE_GATEWAY` is `1` or
`true`, and `DARWIN_NODE_HW_GATE_NET_RESULT` names the JSON.
`DARWIN_NODE_HW_GATE_EXECUTE=1` without a result refuses to pass. With
the gateway variable unset the test skips even when execute is set, so
a NAT or `bridge100` run is not scored as isolation.
`./scripts/hw-gate.sh --stage 3` exits 1 when the isolation test fails.
A skip does not end the script by itself. The older stage 3 skeletons
still skip, so the script exits 2. The scorecard does not attach
`VZFileHandleNetworkDeviceAttachment` and does not cover snapshot
enforcement. Nothing in this stage has run on a Mac Mini. See
[hardware-gate.md](hardware-gate.md).

## API-server auth test

`make test-kubelet-auth` (Linux, `//go:build integration`) downloads
controller-runtime envtest binaries (kube-apiserver and etcd, Kubernetes
1.35) and calls the same `kubeletAuth` handler `runVK` installs, over the
same live client-CA bundle the handshake uses. The kubelet client in that
test is a ServiceAccount allowed only to create TokenReview and
SubjectAccessReview.

Verified when `ClientCA` is set:

- A client certificate signed by that CA is authenticated, and
  SubjectAccessReview allows `get` on `nodes/log` for this node's name.
- A bearer token for a real ServiceAccount is authenticated via
  TokenReview, and SubjectAccessReview allows `get` on `nodes/proxy`
  for this node's name.
- SubjectAccessReview denies that certificate on `nodes/proxy`, denies a
  certificate bound to a different node name, denies a ServiceAccount
  with no binding, and denies the proxy ServiceAccount on `nodes/log`.
- Anonymous requests are rejected with 401. An invalid bearer token is
  rejected with 401. A client certificate signed by a different CA is
  rejected during the TLS handshake.
- A missing or invalid client CA fails closed. Loading the file returns
  an error and does not install `NoAuth`.
- Unit tests replace the CA file and accept a certificate from the new
  bundle, and they keep the previous bundle when the replacement is
  empty or not a certificate.

`go test ./...` does not run this test. Without `KUBEBUILDER_ASSETS` or
`DARWIN_NODE_ENVTEST_DOWNLOAD=1`, `go test -tags=integration` runs the
fail-closed CA cases and skips the live API server. The Linux CI job
`kubelet auth envtest` sets the download flag and fails if the binaries
cannot be fetched.

Not verified here: `scripts/hw-gate.sh` on a Mac, the older `make test-hardware`, and a 24 hour `make soak IMAGE=...` result. A green CI job is not a hardware pass. The short fake-runtime soak is `make soak`. The shipped SimVZ latency file `pkg/runtime/simvz/testdata/latency_example.jsonl` is placeholder data, not a measurement.
A nil client-CA bundle still installs `nodeutil.NoAuth` inside
`kubeletAuth`. Cluster startup never passes that nil: `RequireKubeletClientCA`
returns first. The unit tests in `cmd/darwin-node/kubelet_auth_test.go`
are the callers that pass a nil bundle.

## Node identity

The process should authenticate to the API server as a node, not as a
ServiceAccount. The username is `system:node:<nodename>` and the group is
`system:nodes`. `<nodename>` is the `--nodename` flag. A client certificate
uses that name as the subject CommonName and `system:nodes` as the
Organization. The API server's Node authorizer and NodeRestriction
admission plugin are on by default.

`--rotate-client-certificates` issues that client certificate, and the
flag is off unless it is set. With the flag on, the process is
`system:node:<nodename>` in `system:nodes`, so NodeRestriction and the
Node authorizer can apply. The ServiceAccount kubeconfig remains the
default: with the rotation flags off, startup still loads `--kubeconfig`
once. darwin-node does not approve CertificateSigningRequests. An
approver outside this process has to sign the client CSR and the
serving CSR. `deploy/csr/` does not grant `create` on signer
`kubernetes.io/kubelet-serving`. See
[node-certificates.md](node-certificates.md).

Together the Node authorizer and NodeRestriction allow this process to:

- create its Node, get that Node, and update or patch that Node object and its status
- list and watch pods with `spec.nodeName` equal to this node
- update status of pods bound to this node, and delete those pods
- get Secrets and ConfigMaps referenced by those pods
- create `serviceaccounts/token` for the service account of those pods
  (the projected token Kubernetes adds to pods by default)
- create and update its lease in `kube-node-lease`
- create TokenReview and SubjectAccessReview objects for the kubelet
  webhook authenticator

NodeRestriction does not apply to a ServiceAccount. The chart's default
`rbac.identity` is `node`, and that mode renders no Role and no
ClusterRoleBinding.

`rbac.identity=serviceaccount` is the fallback when a node client
certificate cannot be issued. It binds the chart ServiceAccount.
`rbac.namespaces` must list every namespace whose pods this Mac may run.
Secret get, ConfigMap get, pod delete, pod status update, and
`serviceaccounts/token` create are a Role in each of those namespaces.
They are not cluster-wide. Pod list/watch stays on the ClusterRole because
virtual-kubelet's informer lists at cluster scope with a `spec.nodeName`
field selector, which a Role cannot authorize. The lease Role is only in
`kube-node-lease`, with get, create, update, and patch.

The supervisor version-skew cordon is a JSON patch of the Node
object: `spec.unschedulable` and annotation
`darwin-node.io/cordoned-by=supervisor-skew`. It is not a
`nodes/status` write. Virtual-kubelet's status publisher patches
only `nodes/status`, so the condition `SupervisorVersionSkew` can
show while `spec.unschedulable` stays as it was. On Kubernetes 1.32 and 1.35
the Node authorizer allows `create`, `update`, and `patch` on the
node object. NodeRestriction allows `spec.unschedulable` and
annotations on the node's own object, and it rejects a change to
taints, ownerReferences, `spec.configSource`, or labels outside the
kubelet set. A cluster that does not run the Node authorizer, or
whose only allow for this user is `patch` on `nodes/status`, denies
the spec patch. The GET of this node still runs. If it shows an
operator cordon, the agent does not clear it. If the patch is
denied, a cordon this agent meant to take is left unset, and one it
already took stays until a client that can patch the node object
clears it.

`rbac.identity=serviceaccount` grants `get`, `list`, `watch`, `create`,
`update`, and `patch` on `nodes` (chart 0.3.1) so that identity can
make the same write. `list` and `watch` also feed NodePort backends in
a `NetPolicySnapshot`. The agent calls patch, not update. The rule is cluster-wide.
NodeRestriction does not apply to a ServiceAccount, so this identity
can change any node's spec. Prefer `rbac.identity=node`.

The same serviceaccount ClusterRole grants `get`, `list`, and `watch`
on `pods`, on `services`, on `endpointslices` (`discovery.k8s.io`),
and on `networkpolicies` (`networking.k8s.io`). It also grants `get`,
`list`, and `watch` on `namespaces`, and adds `list` and `watch` on
`nodes` beside `get`, `create`, `update`, and `patch`. Those reads
feed the egress-only warning and `NetPolicySnapshot`
(`namespaceSelector` labels, and Node `InternalIP` for NodePort
backends). The compiler starts only for `--vm-network=userspace`, and
only when a list of pods, namespaces, services, nodes, endpointslices,
and network policies is allowed. `rbac.identity=node` is the chart
default and renders no Role and no ClusterRole, so it does not receive
those list/watch rules. The Node authorizer may already allow Services.
It does not grant EndpointSlices, NetworkPolicies, or namespace label
reads, and this chart does not add a binding for the node identity.
A node-identity install that compiles snapshots needs that binding
separately. See [network-policy-snapshot.md](network-policy-snapshot.md).

`cmd/darwin-node` calls `engine.New`, and the `Recover` inside it,
before `clusterClient`. With `--rotate-client-certificates` the node
client exists only after the CSR is signed. The skew cordon does not
attach a kubeconfig client in that mode, and the process does not
call `(*engine.Engine).SetSkewNodeClient` after the certificate
exists. Cluster mode marks the read required, so a hold does not
claim the cordon: an operator cordon is left in place, and a skew
cordon from a previous process is not cleared. See
[vm-supervisor-versioning.md](vm-supervisor-versioning.md).

Virtual-kubelet also starts cluster-wide Secret and ConfigMap informers.
Neither chart identity grants that list, and the Node authorizer denies
it. The informer cache stays empty. `env` `secretKeyRef`,
`configMapKeyRef`, and `envFrom` are resolved from that cache, so those
references do not resolve. Put those values in a volume. Volume secrets,
image pull secrets, and projected service account tokens are read by name
(`KubeResolver`). The node identity may get objects a pod on this node
references, and may create that pod's service account token. The
ServiceAccount identity may get Secrets and ConfigMaps, and may create
`serviceaccounts/token`, in `rbac.namespaces` only.

## hostPort

- The proxy is a userspace TCP splice on the host. It is not a CNI plugin.
- A dial to the guest stops after 5 seconds. One pod may hold 256
  connections and the node 512, including a dial that has not finished.
  The next connection is closed and is not dialed. When one side ends,
  the other is half-closed and both are fully closed after 5 seconds.
  Deleting or failing the pod closes the listeners and the live
  connections. There is no flag for these bounds.
- `kubectl attach` does not start a shell. The guest agent has no RPC
  that joins the running workload's stdio. The handler returns
  `attach is not supported; use kubectl exec or kubectl logs -f` for
  the VM container and for a sidecar.

## Guest agent

- launchd, root inside the *guest*, not on the host. The host treats
  that process as hostile: it can send any JSON it wants.
- vsock is the only agent transport. It is not routed and not visible
  to other VMs (each VM's vsock is isolated; Apple sets guest CID
  independently). There is no TCP listener and no TCP dial. The pod
  token stays in the 0600 file on the control share and is sent only
  on the vsock handshake. It is generated at CreatePod and never logged.
  A pod that adopts a warm VM gets a new token, written with a temp file
  and rename, before the pod dials. The warm-boot token is not reused.
  The supplied guest watches that file about every 2s. The fake runtime
  used in tests is told the new token directly. A dial retry covers the
  watch interval on a real guest.
- Control frames are capped at 64 KiB. Stream and materialize frames
  may be up to 16 MiB. A frame over its cap, or JSON nested deeper
  than 32, closes the session. Unknown JSON fields are ignored.
- Handshake carries the host's protocol range and capability list.
  The guest replies with the selected protocol, its version, and its
  own list. The session uses the intersection. An older agent that
  omits the list keeps working; the intersection is empty and optional
  features stay off.
- Workload exit codes are stored in 0..255. Below 0 becomes 0, above
  255 becomes 255. A guest can already report success. Guest text
  copied into PodStatus or an event is limited to 1024 printable
  UTF-8 characters.
- CPU and memory figures from the guest are untrusted telemetry for
  `kubectl top`. Scheduling uses the host probe and the pod's
  requests, not these numbers. An agent without the `metrics`
  capability does not supply them; the metrics API then reports the
  configured VM size.
- `kubectl exec` returns the command's exit code. A non-zero status
  is that code, not a transport error.
- Exec argv comes from the Kubernetes API (kubectl exec / probes). Same
  trust model as kubelet. There is no extra in-guest authorization.
- `Adopt` does not make the guest trusted. The host draws
  `host_entropy_64b` and checks the response before Materialize or
  Workload: `reseed_ok`, a 32-byte sample that is not all zeros, a
  constant-time proof `SHA256(host_entropy_64b || sample)`, a guest
  clock within 500ms, and a UUID-shaped `io_platform_uuid`. A sample
  this engine has already accepted is rejected. The engine keeps 1024
  samples and then drops the oldest, which may then be presented again.
  Entropy and samples are not copied into pod status text. `Adopt`
  reports `io_platform_uuid` and does not rotate the ECID.
  Virtualization.framework has no vmgenid, and this tree does not
  restore a saved VM. See [guest-adopt.md](guest-adopt.md).
- Each pod gets a fresh user keychain before Workload. The password is
  drawn in the guest and is not a request field, a response field, or
  pod status. Golden `login.keychain-db` and `login.keychain` are
  renamed out of the user search list. The System keychain is left in
  place. A failure fails the pod and does not start the workload.
  Missing capability `ephemeral-keychain`, or `unknown_method`, fails
  the pod unless `DARWIN_NODE_ALLOW_LEGACY_GUEST=1` or `true`. That
  variable skips only the missing-capability case, for Adopt and for
  this keychain, and logs a warning. Default off. A failed create,
  unlock, default, search list, or hide still fails the pod. Protocol
  stays 1. See [guest-keychain.md](guest-keychain.md).
- Missing capability `adopt`, or an `unknown_method` response, fails
  the pod. `DARWIN_NODE_ALLOW_LEGACY_GUEST=1` or `true` skips only that
  case, and the same missing-method case for `ephemeral-keychain`, and
  logs a warning. Default off. A bad proof, a zero sample, a
  duplicate sample, or any other Adopt error still fails the pod. A
  failed keychain step still fails the pod. The variable is read in
  the engine. It is not a field on the node config.
- `DARWIN_NODE_GUEST_SOFTWARE_PLATFORM=1` or `true` forces the in-memory
  Adopt and keychain platforms inside `darwin-guest-agent`. SimVZ sets
  it when it execs the test child, so that child does not reseed, rename
  the Mac running the test, or create a keychain on it. The launchd job
  inside a VM image does not set it. Default off.

## hostPath

- Default deny. Empty `--allowed-host-paths` /
  `DARWIN_NODE_ALLOWED_HOST_PATHS` (comma-separated prefixes) rejects every
  `hostPath` volume at admission (`ValidatePod`) and again in
  `volume.Materialize`.
- Allowed prefixes are compared after `filepath.Abs` and `EvalSymlinks`. A
  path must equal a prefix or be a child (`prefix/` ...). Sibling names such
  as `/Volumes/Workevil` do not match `/Volumes/Work`.
- The host root `/` is never shared into a guest, even if `/` is on the
  allowlist.
- `HostPathType` is enforced: Directory, File, Socket, CharDevice,
  BlockDevice, plus DirectoryOrCreate / FileOrCreate (those two may create).
- A sidecar bind resolves the path again (`EvalSymlinks`) and checks the
  allowlist on that result. Docker receives the resolved path. A symlink
  whose target leaves the allowlist, or whose final path is `docker.sock`,
  is rejected. Replacing the original symlink after that check does not
  change the mount. Replacing the resolved directory itself is still a
  host-root race.

## Sidecars

Linux sidecars and init containers run in host Docker. The VM container
is not subject to these checks. CPU and memory requests of init
containers and sidecars are charged to the one VM at admission. Those
processes still start here. The VM boots at container 0's size, default
2 vCPU and 4 GiB, which is not the admission sum. See
[admission.md](admission.md).

`CreatePod` runs the macOS VM pod profile before these checks. A
rejection is stored `Failed`, recorded as a Warning event, and returned
before a slot is taken. Reason `UnsupportedPodField` covers
`spec.hostNetwork`, `spec.hostPID`, and `spec.hostIPC` set true,
`securityContext.privileged`, a non-empty `capabilities.add`, a
`seccompProfile` other than unset or `RuntimeDefault`,
`appArmorProfile`, `seLinuxOptions`, and `procMount: Unmasked`, on the
pod or on a container, init container, or ephemeral container where
that field exists. Reason `UnsupportedVolume` covers `volumeDevices`
and any volume source other than `emptyDir`, `secret`, `configMap`,
`downwardAPI`, allowlisted `hostPath`, and `projected` limited to
`serviceAccountToken`, `secret`, `configMap`, and `downwardAPI`.
`restartPolicy` `Never`, `OnFailure`, and `Always` are admitted.
`Always` restarts the guest process inside the same VM and still uses
one slot. `UpdatePod` does not run the profile check again. The engine
rejects a spec change other than labels and annotations. A reorder of
container `env` is the same spec. Legacy seccomp and AppArmor
annotations are not read. The table is [admission.md](admission.md).

`deploy/admission/validatingadmissionpolicy.yaml` is a cluster-side CEL
`ValidatingAdmissionPolicy` and binding with `failurePolicy: Fail`.
Apply that file on its own, or set `admission.podProfilePolicy.enabled`
(default `false`) so the Helm chart renders it. The rendered
runtimeClassName comparison uses `runtimeClass.name`. CI parses the
manifest. It has not been applied to a live API server.

- Each pod gets its own bridge network (`darwin-node-<uid>`). Containers
  in that pod share it. The bridge is not `--internal`: the daemon's
  gateway can still reach the host network. A pod's network is removed
  with the pod, and a network labeled `darwin-node=pod` with that name
  prefix is removed if the process finds it still there at startup.
- `runAsUser`, `runAsGroup`, `readOnlyRootFilesystem`, and capability
  drops are applied. `no-new-privileges` is always set.
  `allowPrivilegeEscalation: true` is rejected on this sidecar path,
  before a VM slot is taken. `runAsNonRoot` requires an explicit
  non-zero `runAsUser`. The image `USER` is not inspected.
  `supplementalGroups` and `fsGroup` are not applied.
- A mount of `docker.sock`, including a symlink that resolves to a file
  of that name, is rejected.
- HTTP and TCP probes dial the container address from Docker inspect.
  An empty host, `localhost`, or a loopback address means that container
  address. Any other host is rejected and is not dialed. Loopback,
  unspecified, link-local, and multicast inspect results are refused, so
  a probe cannot target the node's own addresses. A named port is
  resolved from that container's ports before the dial. An unknown name
  stays port 0, the probe fails, and nothing is dialed. The HTTP client does
  not use `HTTP_PROXY` and does not follow redirects. A failure message
  is `HTTP <code>`, `probe dial failed`, `probe timed out`, or
  `probe canceled`. Response bodies are discarded and are not written
  to pod events or conditions. On a Mac where the host cannot route to
  the Docker bridge, the probe fails with `probe dial failed`.
- `valueFrom` (`configMapKeyRef`, `secretKeyRef`, `fieldRef`,
  `resourceFieldRef`) is resolved for the sidecar. `envFrom` is
  rejected. A missing non-optional key fails the container. The error
  does not include the secret value.
- Sidecar image pulls use the pod's `imagePullSecrets`, matched to the
  image registry the same way VM pulls are. A secret for one registry
  is not sent to another.
- CPU and memory limits are the container's hard cap (`NanoCPUs`,
  `Memory`). Requests set shares and memory reservation, and they are
  the cap when no limit is set.
- `subPath` is the file or directory inside the volume, after symlink
  resolution, and it must stay inside that volume. `subPathExpr` is
  rejected. The runtime does not create missing `subPath` directories.
- An exec probe's stream is closed when its context ends, so a probe
  that never returns does not hold pod delete or the VM slot. `kubectl
  exec` copies stdin. `kubectl logs` with no tail reads the whole log.

## Secrets and ConfigMaps

- Materialized on the host under `cache/pods/<uid>/volumes/<name>` with
  0700 directories, 0600 secret files.
- Docker binds of ConfigMap, Secret, projected, and downwardAPI volumes are
  read-only, including when the pod's volumeMount is not. emptyDir and
  hostPath still follow the mount's readOnly flag.
- Each rewrite writes the bytes with `O_NOFOLLOW` into a new directory and
  publishes them by renaming a `..data` symlink, the same shape as kubelet's
  AtomicWriter. A symlink or hard link left at the visible name is replaced,
  not opened. `..` names are reserved for that directory.
- Copied into the guest by the agent (`mode=copy`) so the automount folder
  is not the long-term home of secret bytes. The copy skips `..` names and
  follows the visible symlinks, so the guest gets regular files.
- Deleted recursively on pod teardown *after* `machine.Stop` returns, so
  the guest cannot write through virtio-fs while backing files are removed.
- Crash recovery (`Engine.Recover`, run from `engine.New`) deletes
  `cache/pods/<uid>` directories that are not in the slot table, including
  ones only a minute old. With `--vm-supervisor` left off, a crash kills
  the VMs, so those directories are secrets and overlays, not live
  machines, and they are not rebuilt into the slot table. The pods are
  not started again from the deleted disks: on the same boot, `Never`
  is marked `Failed` (`NodeRestarted`); `Always` and `OnFailure` follow
  restart semantics. A host reboot whose `started` ledger records
  another boot marks `Never` `Failed` / `HostRebooted` instead, and does
  not acquire the slot. `Always` and `OnFailure` keep the one-restart
  credit and boot again. A missing ledger, `{}`, unreadable JSON, a
  `pod_uid` that does not match the directory, or a current boot that
  cannot be read stays on `NodeRestarted`. See
  [host-reboot.md](host-reboot.md).
  Drain the node before each upgrade on the same-boot path. With the flag on,
  startup calls the supervised runtime's `Recover` first and holds the
  slot of a live supervisor, so that pod directory, its disk, and
  `control/agent-token` stay and the guest is redialed. A dead
  supervisor keeps the settlement above. `cache/warm` leftovers from the previous process are
  removed at the same time. A directory whose uid already holds a slot is
  left alone. See [vm-supervisor-recovery.md](vm-supervisor-recovery.md). The committed cache store is not rewritten from the orphan.
  An arbitrary pod cannot replace a named cache: the share is read-only
  unless `cache-write.darwin.node/<name>` is `true` and `--cache-writers`
  names that namespace or ServiceAccount, and the commit runs only after
  exit 0, by cloning to `<store>.tmp` and renaming it into place. A write
  annotation outside the list emits `CacheReadOnly` and the share stays
  read-only. A graceful delete of a pod that is still running leaves the
  previous store. See [cache-volumes.md](cache-volumes.md). The virtio-fs
  read-only bit is what the guest mount is given; confirming a booted
  macOS guest cannot write through it still needs Apple hardware.
  APFS snapshots taken while secret files still exist on disk may retain
  those bytes until the snapshot is dropped.

## Images

- Cluster mode rejects a host directory as the pod image. A cache path or
  another pod's overlay cannot be named as `image`. `--standalone` still
  boots a local bake. A symlink in an image directory (the directory
  itself, `disk.img`, or `aux.img`) is rejected, and clonefile does not
  follow a symlink. `image.CloneOverlay` creates the pod directory with
  `mkdir` at mode 0700 and `clonefile(2)` of `disk.img` and `aux.img`
  individually. It does not clone the directory. On darwin, `ENOTSUP`
  returns an error that says a full copy was refused. Non-darwin
  byte-copies through `internal/clonefile.File`. A failure removes the
  directory this call created. See [pod-disk-clone.md](pod-disk-clone.md).
- Pull authenticates with dockerconfigjson from the pod's pull secrets.
  The entry is chosen by registry host, using the kubelet docker-config
  rules (host and port, path prefix, `*` in a host label, `/v1/` and
  `/v2/` meaning the host, `index.docker.io/v1/` for Docker Hub). The
  `auth` field (`base64(username:password)`) is decoded. A secret for one
  registry is not sent to another, including a delta image's base.
- A cached image is used only after the registry accepts this pod's
  credentials. Anonymous success is a public image. `imagePullPolicy:
  Always` pulls again. `IfNotPresent` and `Never` still do the manifest
  check, so a registry that is down refuses the cache.
- Adopting a warm VM for a private image uses that same check, with the
  pod's own pull credentials. A committed pull cache that this pod cannot
  authorize is not adopted; the pod cold-boots. A warm image with no
  committed cache (a local bake the fake runtime never pulled) is not
  sent to the registry. An authorization failure does not fail the pod
  by itself.
- The cache directory name is the sha256 of the full reference. Older
  names (`:` rewritten to `--`, `/` to `_`) are deleted on startup and
  are not renamed onto the new key. The next start pulls again.
- Uncompressed sha256 is verified before a VM is started from cache.
- We do not run untrusted host code from the image; we boot it as a VM.
- `CreatePod` decides that container 0 is a macOS disk by repository
  name, before any pull. The last component must be `macos`, `macosvm`,
  `macosvz`, or `darwin-node`, or start with `macos-`, `macosvm-`,
  `macosvz-`, or `darwin-node-`. A custom name needs annotation
  `darwin.node/disk-image: "true"`. That annotation accepts any
  parseable registry reference, including a Docker Hub library image.
  It does not bypass the OS checks. Admission does not pull.
- The pull identifies the boot disk by media type
  `application/vnd.darwin-node.disk.v1` (Agoda
  `application/vnd.agoda.macosvz.disk.image.v1` is accepted on read) or
  by the layer title `disk.img`. A pull that does not materialize
  `disk.img` fails. The name check above is not that media-type check.
- Image signature checks are opt-in. With no policy file the node still
  pulls any image admission allowed. `--image-policy`
  (`DARWIN_NODE_IMAGE_POLICY`) requires a keyed cosign signature for
  rules whose `action` is `verify`, before layers are downloaded and
  before a pod takes a VM slot. A bad signature fails the pod
  `ImageSignatureInvalid`. A rule that refuses the reference fails it
  `ImagePolicyDenied`. Both are terminal. See
  [image-policy.md](image-policy.md). Diagnosis is in
  [Troubleshooting](image-policy.md#troubleshooting).

## Projected service account tokens

- Each `serviceAccountToken` projection is minted with its own audience
  and expiration. Two paths do not share one token.
- `TokenRequest` errors and empty tokens fail pod admission. The node
  does not create the token file in that case.
- While the pod is running, the watch loop refreshes at half the
  remaining lifetime, republishes the host file (mode 0600) through the
  same atomic write, and asks the guest agent to copy it again.
- A failed refresh leaves the previous file in place. Once the recorded
  expiration has passed, the pod fails and its VM slot is released.

## emptyDir size

`sizeLimit` is the sum of regular-file sizes under the host directory,
checked on the probe interval. The walk does not follow symlinks. An
absolute symlink is a guest path and is not an error. A dangling symlink
is not an error. A file that disappears during the walk is not an error.
A relative symlink that lexically leaves the directory fails the pod, and
the pod message does not include the host cache path. Usage over the limit
fails the pod. This is a host-side check between ticks, not an APFS quota.

## SSH fallback

- Off by default. Opt in with `DARWIN_NODE_ENABLE_SSH_FALLBACK=true` and
  `DARWIN_NODE_SSH_USER`. Without both, exec returns `guest agent not connected`.
- Key-based auth only (`DARWIN_NODE_SSH_PRIVATE_KEY_PATH` or
  `DARWIN_NODE_SSH_PRIVATE_KEY_BASE64`). Password authentication has been
  removed: `VZ_SSH_PASSWORD` / `DARWIN_NODE_SSH_PASSWORD` fail config
  validation (`password auth removed`).
- Fail-closed host-key verification: set `DARWIN_NODE_SSH_KNOWN_HOSTS` or pin
  `DARWIN_NODE_SSH_HOST_KEY` (OpenSSH authorized_keys line). Missing both
  refuses the connection and does not dial. Image `config.json` may record
  `guestSSHHostKey` for operators to pin.
- Exec argv is strictly single-quote escaped so `;`, `$()`, backticks, and
  quotes stay literal arguments rather than a remote shell.
- Prefer baking the guest agent into images. SSH is last-resort exec only.

## Per-VM supervisor

`--vm-supervisor` defaults to `off`. The in-process VM, the kubelet TLS
setup, the virtualization entitlement, and the guest agent's handshake
stay as they are. With the flag on, the run directory is the local trust
boundary for the slot. The full model is
[vm-supervisor.md](vm-supervisor.md).

- The run directory is mode `0700` and owned by the service user. The
  boot lease `<run dir>/slots/slot-N/lease.json` is mode `0600`. Another
  local user cannot connect or swap the lease.
- On accept, the supervisor reads the peer uid (`LOCAL_PEERCRED` on
  macOS, `SO_PEERCRED` on Linux) and requires it to equal its own uid.
  `ENOTCONN` closes the connection. That close is not an authentication
  failure and does not stop the VM. Root can still impersonate the uid.
  The service account is the boundary.
- The HMAC token in the lease stops a restarted agent from adopting a VM
  whose lease was replaced. Anyone who can read the lease can replay it,
  which is why the directory is `0700`. The lease does not store the
  guest-agent token.
- Lease JSON also stores `host_boot_id` (host boot session:
  `kern.bootsessionuuid` on Darwin, `/proc/sys/kernel/random/boot_id`
  on Linux) and `supervisor_proc_start` (OS start time of
  `supervisor_pid`). These are not the VM boot UUID in `boot_id`, and
  they are not part of the socket hello/ready handshake. An empty boot
  id, a mismatch, a zero start time, or a missing process fails
  `supervisor.Adopt` before the dial, and that pid is not signalled.
  On the same boot a reused PID fails because `supervisor_proc_start`
  does not match. That fence is unchanged. After that rejection,
  `Recover` sends `StopVM` to a supervisor that is still listening and
  deletes the lease, so an old lease is not reattached. The started
  ledger `cache/pods/<uid>/started` is mode 0600 in the existing pod
  cache and records `kern.boottime` plus `host_boot_id` when the kernel
  has one. Writing it adds no privilege. A proved host reboot does not
  reach this fence: Recover does not dial that slot. See
  [vm-supervisor-hardening.md](vm-supervisor-hardening.md) and
  [host-reboot.md](host-reboot.md).
- A supervisor the agent spawns appends stdout and stderr to
  `<run dir>/slot-N.supervisor.log` (mode 0600). Stdin is `/dev/null`.
- The supervisor does not parse the guest protocol. A hostile guest
  cannot drive the control socket through the vsock stream. The stream
  is handed to the agent.
- A process running as the same uid can call `StopVM`. That is the same
  privilege the in-process runtime has.
- The datagram descriptor from `AttachChannels` is handed to the agent.
  The agent must not read it while a userspace gateway is running.
  With `--vm-network` left at `nat`, the descriptor is not bridged to
  host NAT, so a guest booted with the supervisor on has no host
  network. `--vm-network=userspace` runs the gateway inside the
  supervisor. The node plist passes `--vm-network` `nat`.
  See [Guest egress](#guest-egress),
  [vm-network-opt-in.md](vm-network-opt-in.md), and
  [egress-gateway.md](egress-gateway.md).
- The adapter calls `supervisor.Adopt` on first attach and on `Recover`
  (a fresh Connect, then the death watch). The slot is released once
  on `supervisor lost`. With `--vm-supervisor` on, engine startup calls
  that `Recover`. A live supervisor matching `cache/pods/<uid>` is
  reattached as `Running`: the slot stays held, the disk and
  `control/agent-token` stay, the guest is redialed through the adopted
  fd, and no new VM is booted. Init is not applied again. The workload
  is sent once when an equal-major handshake says it has not started.
  Sidecars are created again. A wire-major mismatch, a supervisor with
  no wire major, or a protocol-major rejection does not stop the VM.
  The slot stays held and the node is cordoned `SupervisorVersionSkew`
  / `WireMajorMismatch` until the last held supervisor exits. The node
  is made schedulable again only while
  `darwin-node.io/cordoned-by=supervisor-skew` is still set. An
  operator cordon is left in place, and an operator who clears
  `spec.unschedulable` during the hold is not patched back
  (`SupervisorSkewOperatorUncordon`). The cordon write is a JSON
  patch of the Node object, not `nodes/status`. A denied patch
  leaves a new cordon unset and leaves one this agent already took
  until a client that can patch the node clears it. With
  `--rotate-client-certificates` the process does not call
  `SetSkewNodeClient`, so that hold does not clear an operator
  cordon or a previous skew cordon. See
  [vm-supervisor-versioning.md](vm-supervisor-versioning.md). A dead
  supervisor on this boot keeps the
  node-restart settlement. A recorded host reboot is `HostRebooted` for
  `Never` and does not wait on the dead-man. An orphan supervisor is stopped and its slot
  is released. A supervisor lost while the pod is `Running` is reason
  and message `supervisor lost`, with no replacement boot. Any other
  unexpected stop is still `macOS VM Failed unexpectedly`. The flag
  stays default off. `Connect` during `Start` on real
  Virtualization.framework is hardware-pending. See
  [vm-supervisor-recovery.md](vm-supervisor-recovery.md).

## What we will not do

- Accept SSH password authentication (including the former Agoda
  `VZ_SSH_PASSWORD=master` plist pattern).
- Catch and retry `VirtualMachineLimitExceeded` (would hide a quota bug).
- Mount `/` of the host into a guest.
