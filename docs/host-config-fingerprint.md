# Host-config fingerprint

One Mac Mini is one node. An external reconciler (Ansible, MDM, or a
future CAPI controller) needs a single value that says "this host is
still the config we rolled out", plus a condition it can gate a canary
on. This process computes that value. It does not apply config and it
does not roll a binary forward.

## What is hashed

The fingerprint is SHA-256 over RFC 8785-style canonical JSON: object
keys sorted by UTF-16 code unit, no insignificant whitespace, no HTML
escaping. Integers are the only numbers. The document has these fields:

| Field | What it is |
| --- | --- |
| `darwin_node_sha256` | SHA-256 of the running binary |
| `supervisor_sha256` | SHA-256 of the on-disk supervisor binary (`--supervisor-binary`, or the running binary when `--vm-supervisor=on`). Empty when the supervisor is off |
| `supervisor_wire_major` | `pkg/supervisor` wire major. Empty when the supervisor is off |
| `guest_proto_range` | `min..max` protocol versions this binary speaks, for example `1..1` |
| `launchd_plists_sha256` | SHA-256 of a canonical map of configured plist base names to the SHA-256 of the plist after per-host fields are removed. A missing file is the string `absent`, not an error. The directory is not part of the hash |
| `pf_anchor_sha256` | SHA-256 of `--pf-anchor` after interface names, IP addresses, and MAC addresses are replaced with `<if>`, `<ip>`, and `<mac>`. Empty when the flag is unset. A missing file is `absent` |
| `host_invariants` | Allowlisted `pmset`, `sysctl`, softwareupdate, and `mdutil` readings. See below |
| `agent_config_sha256` | SHA-256 of the normalised flags: slot capacity, memory reserve, cache budget, network mode, vm network, deadline ceiling, image GC, supervisor mode, and the rollout ring. Paths, bind addresses, and names are not in that document |

`darwin.node/config-hash` is the first 16 hex characters. The annotation
`darwin.node/applied-config-hash` is the full 64.

`host_invariants` in the desired component map (below) is the SHA-256 of
the canonical invariants object, not the object itself.

### Host invariants

The prober is an interface. Linux and unit tests inject a sample. The
darwin build shells out, each command with a 2 second timeout:

- `pmset -g` for sleep, disksleep, displaysleep, womp, autorestart,
  powernap, hibernatemode, tcpkeepalive, ttyskeepawake, standby.
  `hibernatefile` and any other path are dropped.
- `sysctl` for `kern.maxfiles`, `kern.maxfilesperproc`, `kern.maxproc`,
  `net.inet.ip.forwarding`, `net.inet6.ip6.forwarding`.
- `defaults read /Library/Preferences/com.apple.SoftwareUpdate`, or
  `softwareupdate --schedule` if that file cannot be read.
- `mdutil -s /`, reduced to `enabled`, `disabled`, or `unknown`. The
  volume path is not kept.

Any other key a prober returns is dropped before the hash.

Automatic macOS updates are on when any of automatic check, automatic
download, automatic macOS install, critical update install, or config
data install is on. That forces condition reason `AutoUpdateEnabled`
even when the hash matches. A node that will update itself is not a
current canary.

Real pmset, sysctl, softwareupdate, and mdutil values are
hardware-pending. They have not been confirmed on a Mac Mini. Linux
publishes an empty invariant map.

## What is not hashed

These never change the fingerprint and are not written into the JSON
that is hashed:

- node name and provider ID
- serial number and IOPlatformUUID
- IP addresses and MAC addresses
- TLS certificates, private keys, and the client CA path
- tokens, pull secrets, kubeconfig, and SSH key material
- cache directory contents
- bind addresses (`--listen-address`, `--metrics-address`)
- filesystem paths: `--allowed-host-paths`, `--warm-image`, the image
  policy file, and the OpenTelemetry endpoint. Whether a policy path or
  an endpoint is set is hashed (`image_policy_set`, `otel_enabled`); the
  path and the URL are not. Two hosts with different policy file
  contents but both "set" therefore share that part of the hash. The
  policy bytes are not part of this fingerprint.

Drain-gated readings are reported as labels and are not in the hash,
because changing them means rebooting or replacing the host:

- `darwin.node/host-os-build` is `kern.osversion`
- `darwin.node/host-os-version` is `sw_vers -productVersion`

A Virtualization.framework entitlement hash is not collected.
TODO(hardware-pending): hash `codesign -d --entitlements` of the running
binary when that read is cheap and stable on a Mac Mini. Until then the
value is omitted rather than published as a placeholder.

## Node objects

Labels (values are Kubernetes label values, at most 63 characters):

| Label | Value |
| --- | --- |
| `darwin.node/config-hash` | 16 hex characters, once a probe has succeeded |
| `darwin.node/host-os-build` | `kern.osversion`, when the prober read it |
| `darwin.node/host-os-version` | product version, when the prober read it |
| `darwin.node/agent-version` | the build's version string |
| `darwin.node/supervisor-wire-major` | wire major when `--vm-supervisor=on`, otherwise omitted |
| `darwin.node/rollout-ring` | `--rollout-ring` (`canary`, `early`, or `stable`). Omitted when the flag is empty |

Annotations this process writes:

| Annotation | Value |
| --- | --- |
| `darwin.node/applied-config-hash` | full SHA-256 |
| `darwin.node/guest-proto-range` | `min..max` |

Annotations the operator writes:

| Annotation | Value |
| --- | --- |
| `darwin.node/desired-config-hash` | full SHA-256 the fleet should be running |
| `darwin.node/desired-config-components` | optional JSON object of component name to the comparable string (the `*_sha256` fields, `supervisor_wire_major`, or `guest_proto_range`) |

Condition `HostConfigCurrent`:

| Status | Reason | When |
| --- | --- | --- |
| Unknown | `HostConfigPending` | the first probe has not finished. Startup does not wait for it |
| False | `AutoUpdateEnabled` | automatic macOS updates are on, even if the hash matches |
| Unknown | `NoDesiredHash` | `desired-config-hash` is unset |
| True | `ConfigMatch` | desired hash equals applied hash |
| False | `BinaryDrift` | `darwin_node_sha256`, `supervisor_sha256`, or `supervisor_wire_major` is the first component that differs |
| False | `PfDrift` | `pf_anchor_sha256` is the first that differs |
| False | `PlistDrift` | `launchd_plists_sha256` is the first that differs |
| False | `SysctlDrift` | `host_invariants` is the first that differs |
| False | `ConfigDrift` | the hash differs and no component map names the difference, or the component JSON does not parse |

The component order is binary, supervisor binary, wire major, pf, plist,
invariants, guest protocol, agent config. The first desired key that
differs wins. `LastTransitionTime` moves only when the status changes.

The probe runs on `--host-config-interval` (default 5m,
`DARWIN_NODE_HOST_CONFIG_INTERVAL`) and again when the node annotations
change. A slow probe does not block process startup and does not block
the node becoming Ready.

## Setting the desired hash

Read it from a host that is already the config you intend to roll:

```
kubectl get node "$NODE" -o jsonpath='{.metadata.annotations.darwin\.node/applied-config-hash}'
```

Write that value onto the nodes in the ring. The component map is
optional; without it a mismatch is `ConfigDrift`.

```
kubectl annotate node "$NODE" \
  darwin.node/desired-config-hash=<64 hex> \
  --overwrite
```

A component map, when you want a specific reason:

```
kubectl annotate node "$NODE" \
  darwin.node/desired-config-components='{"darwin_node_sha256":"<hex>","pf_anchor_sha256":"<hex-or-absent>"}' \
  --overwrite
```

`--rollout-ring` is part of `agent_config_sha256`, so canary and stable
do not share a desired hash when the ring flag differs. Set the desired
hash from a host in that ring.

Helm exposes the two flags as `rollout.ring` and
`rollout.hostConfigInterval`. The chart does not run the agent. Put the
flags in the launchd plist on the Mac. No new RBAC: a ServiceAccount
already has get, list, watch, and patch on nodes, and the
`system:node` identity uses the Node authorizer.

## Canary gate

Promote the next ring only when, for every node in the current ring:

- `HostConfigCurrent` is True with reason `ConfigMatch`
- `darwin_node_supervisor_adopt_failures_total` is not increasing

`darwin_node_host_config_current` is 1 only while the condition is True.
Unknown and False are 0, so a missing desired hash does not look like a
success.

`darwin_node_pod_terminations_total` is not registered yet. The counter
belongs next to the pod phase write, which is in an unmerged change.
Do not alert on that name until it exists.

There is no in-place updater and no controller in this process. Drift
is a signal. Something else has to repair the host or hold the rollout.
