# Image policy

`--image-policy` (`DARWIN_NODE_IMAGE_POLICY`) points at a YAML or JSON
file. With that file set, the node resolves the pod image's manifest
and, when the matching rule says `verify`, requires a keyed
[cosign](https://github.com/sigstore/cosign) simple-signing signature
over that exact digest. The check runs before any layer is downloaded
and before a pod takes a VM slot.

An empty flag, and an empty `DARWIN_NODE_IMAGE_POLICY`, leave the path
empty. Pull behaviour is then unchanged: admission still decides which
repository names may run, and any tag in an admitted repository can
boot. The file is read when the process starts. A missing, empty, or
malformed file, or a key the process cannot read, refuses startup.

## What a signature stops

Pod images are OCI artifacts (`disk.img`, `aux.img`, `config.json`)
pulled from a registry. Anyone who can push a tag in a repository
admission already allows can otherwise boot an arbitrary guest on the
node. A rule with `action: verify` closes that path for the repositories
it matches: the node accepts the manifest only when a trusted public
key signed that digest.

The signature is bound to the manifest digest, so a tag that moves
after signing does not carry the signature. A cache hit re-checks the
digest recorded in `provenance.json` (`manifestDigest`), so removing a
key or turning a rule to `verify` is not skipped by an image already
on disk. A delta pull checks the target manifest before any blob is
copied. The base is pulled afterwards and is checked under the policy
using the base reference.

## Keys and signing

Verification is keyed and offline. The node accepts one signature that
matches any trusted public key. ECDSA signatures are ASN.1 over
SHA-256 and the curve must be P-256. Ed25519 signatures are raw
(`ed25519.Verify` over the payload bytes). Public keys are PKIX PEM
blocks of type `PUBLIC KEY`. The node does not import cosign or
sigstore-go.

The object the node reads is a cosign simple-signing signature: the
tag `sha256-<hex>.sig`, or an OCI referrer whose artifact type is
`application/vnd.dev.cosign.artifact.sig.v1+json`. Cosign 2 writes
that object from `cosign sign --key`. Cosign 3 defaults
`--new-bundle-format` and `--use-signing-config` to true and publishes
a Sigstore bundle (`application/vnd.dev.sigstore.bundle`) instead.
This node does not verify that bundle. On Cosign 3, turn both flags
off so the command still publishes the `.sig` tag. Commands below show
both.

Put only the public key on the Mac. A private key PEM fails startup
(`PEM type "EC PRIVATE KEY" is not PUBLIC KEY`, and the same for
`ENCRYPTED COSIGN PRIVATE KEY` / `ENCRYPTED SIGSTORE PRIVATE KEY`).

### ECDSA P-256

`cosign generate-key-pair` writes an ECDSA P-256 key. The command has
no algorithm flag. `COSIGN_PASSWORD` supplies the password so the
prompt can be skipped. The files are `cosign.key` (private) and
`cosign.pub` (the `PUBLIC KEY` block the policy needs).

```bash
COSIGN_PASSWORD='choose-a-password' cosign generate-key-pair
```

ECDSA P-256 is the combination Cosign 2 and the Cosign 3 legacy path
both sign in the form this node checks.

### Ed25519

`cosign generate-key-pair` does not emit an Ed25519 key. Generate a
PKCS#8 Ed25519 private key and import it. `cosign import-key-pair
--key` reads that PEM (`BEGIN PRIVATE KEY`) and writes an encrypted
cosign private key plus a `PUBLIC KEY` file. The default prefix is
`import-cosign`.

```bash
openssl genpkey -algorithm ED25519 -out ed25519.pem
COSIGN_PASSWORD='choose-a-password' \
  cosign import-key-pair --key ed25519.pem --output-key-prefix ed25519
```

The policy file gets `ed25519.pub`. Sign with `ed25519.key`.

Cosign 2.5 loads that key with a raw Ed25519 signer, which is what
this node checks. Cosign 3 loads an Ed25519 key as Ed25519ph by
default, including when `--new-bundle-format=false`. An Ed25519ph
signature fails here with `signature does not match a trusted key`.
Use Cosign 2 to sign with Ed25519, or stay on ECDSA P-256.

### Sign the digest

Sign the manifest digest. `cosign sign --key` records the digest the
reference resolves to and, on the legacy path, publishes it as the tag
`sha256-<hex>.sig` (the colon in `sha256:<hex>` becomes a dash) on the
same repository. A later push to the same tag is a different digest
and has no signature. Naming `@sha256:...` on the command makes that
digest explicit. `--tlog-upload=false` skips the Rekor upload. The
node does not contact Rekor either way. `--yes` skips the confirmation
prompt.

`crane digest` is one way to print the manifest digest. Any other
tool that prints it is fine. Signing the tag
(`cosign sign --key ghcr.io/org/macos:15`) still signs the digest that
tag points at when the command runs; the signature stays on that
digest when the tag moves.

Cosign 2:

```bash
DIGEST=$(crane digest ghcr.io/org/macos:15)
cosign sign --key cosign.key --tlog-upload=false --yes \
  "ghcr.io/org/macos@${DIGEST}"
```

Cosign 3, legacy simple-signing object:

```bash
DIGEST=$(crane digest ghcr.io/org/macos:15)
cosign sign --key cosign.key --tlog-upload=false --yes \
  --new-bundle-format=false --use-signing-config=false \
  "ghcr.io/org/macos@${DIGEST}"
```

On Cosign 2, check the same digest with the public key before pointing
a node at it. `--insecure-ignore-tlog=true` matches this offline
signature: that verify command otherwise expects a Rekor entry the
node will never read.

```bash
cosign verify --key cosign.pub --insecure-ignore-tlog=true \
  "ghcr.io/org/macos@${DIGEST}"
```

To publish the signature as an OCI 1.1 referrer instead of the `.sig`
tag, Cosign 2 requires `COSIGN_EXPERIMENTAL=1` for
`--registry-referrers-mode oci-1-1`. On Cosign 3, keep the two legacy
flags as well:

```bash
COSIGN_EXPERIMENTAL=1 \
  cosign sign --key cosign.key --tlog-upload=false --yes \
  --registry-referrers-mode oci-1-1 \
  "ghcr.io/org/macos@${DIGEST}"
```

The `.sig` tag is enough. The node tries that tag first.

These commands are `cosign sign --key` writing a simple-signing
payload. The node does not accept a keyless signature (no `--key`), a
Fulcio certificate, a Rekor entry, a Sigstore bundle, or a DSSE
envelope from `cosign attest`. Do not pass `--issue-certificate`: that
asks Fulcio for a certificate, which this check ignores.

## Policy file

The flag and the environment variable name the same file. Precedence
is the usual one: an omitted flag keeps `DARWIN_NODE_IMAGE_POLICY`,
and a flag on the command line replaces it. An empty variable leaves
the current path, so it does not clear a value already set. Register
the flag in the launchd plist, or set the variable there. See
[installation.md](installation.md).

```bash
darwin-node --image-policy /etc/darwin-node/image-policy.yaml
```

```xml
<key>DARWIN_NODE_IMAGE_POLICY</key>
<string>/etc/darwin-node/image-policy.yaml</string>
```

A slot supervisor (`--role=supervisor`) is started with its own
arguments and does not receive `--image-policy`. It inherits the job
environment. When `DARWIN_NODE_IMAGE_POLICY` is set, that process runs
the same startup check and exits if the file cannot be loaded. The
supervisor does not pull images. Putting the path only on the agent's
`ProgramArguments` keeps the check on the agent.

### Schema

| Field | Where | Values |
|---|---|---|
| `defaultAction` | file | Required. `allow` or `deny`. Used when no rule matches. |
| `requireDigest` | file | Optional bool. Default `false`. Starting value for each rule. |
| `rules` | file | Optional list. At most 128 rules. |
| `prefix` | rule | Repository path or registry host. Mutually exclusive with `registry` / `repository`. |
| `registry` | rule | Registry host. Use with `repository`, or alone for every repository on that host. |
| `repository` | rule | Repository path under `registry`, without a leading slash. Requires `registry`. |
| `action` | rule | `verify`, `allow`, or `deny`. Empty with at least one key means `verify`. |
| `requireDigest` | rule | Optional bool. Overrides the file-level value for this rule. |
| `keys` | rule | Public keys. Required for `verify`. Forbidden for `allow` and `deny`. At most 16 keys after PEM blocks are expanded. |

A key entry is one of:

- a PEM string (`-----BEGIN PUBLIC KEY-----` … `-----END PUBLIC KEY-----`)
- `{pem: "<the same PEM>"}`
- `{path: "cosign.pub"}`

`path` and `pem` together are rejected. A relative `path` is joined to
the directory that contains the policy file, so `path: cosign.pub`
next to `/etc/darwin-node/image-policy.yaml` is
`/etc/darwin-node/cosign.pub`. An absolute `path` is used as given.
Several `PUBLIC KEY` blocks in one PEM are all trusted, and each block
counts toward the 16-key limit.

Unknown fields are rejected. The file is one YAML document (JSON is
accepted, because the parser is YAML). An empty file is rejected. The
file must be at most 1 MiB (`1048576` bytes). A key file must be at
most 64 KiB.

`requireDigest` is enforced only for `action: verify`. A tag reference
(`ghcr.io/org/macos:15`) then fails before a signature is fetched. A
digest reference (`ghcr.io/org/macos@sha256:…`) is allowed through to
the signature check. The same field on an `allow` or `deny` rule is
stored and ignored at pull time: `allow` accepts the tag, and `deny`
rejects the reference with `image policy denied`. A reference that
matches no rule uses `defaultAction` and does not require a digest,
even when the file sets `requireDigest: true`.

### Which rule matches

The image name is normalized the same way pull references are.
`macos` and `docker.io/macos` are `docker.io/library/macos`. A prefix
with no slash is a registry host, lowercased, and is not parsed as a
Docker Hub name: `ghcr.io` stays `ghcr.io`, and `127.0.0.1:5000` stays
that host. A prefix with a slash must be a repository name with no tag
and no digest.

`*` is not a glob. A prefix that contains `*`, `?`, or whitespace is
rejected at startup. A match stops at a path boundary, so
`ghcr.io/org` matches `ghcr.io/org/macos` and does not match
`ghcr.io/org2`. The longest matching prefix wins. Equal lengths keep
the earlier rule.

| Prefix | Matches |
|---|---|
| `ghcr.io` | `ghcr.io/org/macos`, and any other repository on that host |
| `ghcr.io/org` | `ghcr.io/org` and `ghcr.io/org/macos` |
| `ghcr.io/org/macos` | that repository and any child path |
| `macos` | `docker.io/library/macos` |

### Worked example

`defaultAction: deny` refuses every repository the rules do not name.
`ghcr.io/org/macos` must be a digest reference signed by `cosign.pub`.
`ghcr.io/org/ci` is pulled with no signature. Anything else is
`ImagePolicyDenied`.

```yaml
defaultAction: deny
requireDigest: false
rules:
  - prefix: ghcr.io/org/macos
    action: verify
    requireDigest: true
    keys:
      - path: cosign.pub
  - registry: ghcr.io
    repository: org/ci
    action: allow
```

An inline key, and a second key for rotation, use the same `keys`
list. Paste the body of `cosign.pub`. A placeholder block fails
startup.

```yaml
keys:
  - |
    -----BEGIN PUBLIC KEY-----
    <contents of cosign.pub>
    -----END PUBLIC KEY-----
  - pem: |
      -----BEGIN PUBLIC KEY-----
      <contents of the next key>
      -----END PUBLIC KEY-----
```

The same file as JSON:

```json
{
  "defaultAction": "deny",
  "requireDigest": false,
  "rules": [
    {
      "prefix": "ghcr.io/org/macos",
      "action": "verify",
      "requireDigest": true,
      "keys": [{ "path": "cosign.pub" }]
    }
  ]
}
```

## What is verified

For `action: verify` the node fetches the manifest, then looks for a
cosign simple-signing signature over that digest:

1. The tag `sha256-<hex>.sig` on the same repository.
2. OCI 1.1 referrers whose `artifactType` is
   `application/vnd.dev.cosign.artifact.sig.v1+json`
   (`GET /v2/<repository>/referrers/<digest>?artifactType=…`).

A `.sig` tag that exists and does not verify fails the pull. Referrers
are not consulted after that. A missing `.sig` tag, or a registry that
answers the referrers route with 400, 404, 405, or 501, is absence.
The node then tries referrers, or treats the image as unsigned when
the referrers route is missing.

Each candidate layer must use media type
`application/vnd.dev.cosign.simplesigning.v1+json` and carry the
annotation `dev.cosignproject.cosign/signature` (standard or raw
base64). The payload bytes are verified as stored. The JSON must have
`critical.type` equal to `cosign container image signature`,
`critical.image.docker-manifest-digest` equal to the resolved manifest,
and `critical.identity.docker-reference` naming the same repository. A
tag in `docker-reference` is ignored. The manifest digest must be
sha256.

`action: allow` does not fetch a signature. `action: deny` does not
either.

At most eight referrer manifests are inspected, and at most eight
simple-signing layers inside one manifest. A signature manifest or a
referrers index larger than 1 MiB, or a payload larger than 256 KiB,
fails the pull as `ImageSignatureInvalid`.

## Cache, delta, and failure

The image pull for a pod runs when the runtime name is `vz` (the
default). It finishes before `acquireColdSlot`. A policy failure fails
the pod, leaves the slot free, and starts no VM.

| Situation | What the node does |
|---|---|
| No policy file | The tag is copied as before. `provenance.json` still records `manifestDigest`. |
| Fresh pull, `verify` | Manifest is resolved and the signature is checked. Layers are copied only after that succeeds, and the copy is pinned to the verified digest. |
| Cache hit (`IfNotPresent`, default) | The committed tree is used only after this pod's credentials are accepted and `VerifyCached` accepts `manifestDigest`. Layers are not downloaded again. The signature is fetched again. |
| `imagePullPolicy: Always` | The cache is ignored. The tag is resolved and verified again. |
| `imagePullPolicy: Never` | The committed cache is required. The same credential check and `VerifyCached` run. There is no layer download. |
| Delta target | The target manifest is verified before any blob, including the base, is downloaded. `provenance.json` on the committed target records the target digest. |
| Delta base | The base reference is pulled through the same policy. A base that matches `allow`, or matches nothing while `defaultAction` is `allow`, is pulled unsigned. A base that matches `verify` and has no good signature fails the target pull. |
| Policy or signature failure on a pod pull | Terminal. The pod is `Failed`. The partial directory `<cache>/image-partial/<key>` is removed. A committed cache already on disk is left in place. The slot is not taken. |
| Registry error while fetching the signature (connection reset, 5xx) | Ordinary pull error. The pod stays `Pending` with reason `BackOff` and the image pull is retried (1s, doubling, capped at 30s). |
| Warm boot (`--warm-slots`) | The warm boot holds a slot while it pulls (`PullIfNotPresent`, anonymous credentials). A policy failure stops that boot and releases the slot. The log line is `warm pool`. |
| Warm adoption | A committed cache that fails the current policy is not adopted. The log is `warm pool: pod is not allowed to adopt this image; cold boot`. The pod then cold-boots, and that pull fails the pod if the image still fails the policy. |

`<cache>` defaults to `~/Library/Caches/io.darwin-node.node`
(`--cache-dir`, `DARWIN_NODE_CACHE_DIR`). `<key>` is the sha256 of the
full image reference. The committed tree is `<cache>/images/<key>/`.
`provenance.json` there has `manifestDigest` set to the OCI manifest
the files were pulled from. A cache written before that field existed,
or a tree whose `manifestDigest` was cleared, fails `verify` with
`cached image <ref> has no signed manifest digest`. The files stay.
Delete that directory, or schedule the pod with `imagePullPolicy:
Always`, after the digest is signed.

A local bake (an absolute path, a path starting with `.`, or a
directory in the process working directory) does not go through this
check. Cluster mode already rejects those paths. `--standalone` still
boots them. `--runtime=fake` does not pull registry images, so it does
not enforce the policy.

A guest that is already running is not stopped by editing the policy
file. The new file is read on the next process start. With
`--vm-supervisor` left off, that restart stops VMs for the usual
process-restart reason. With `--vm-supervisor=on`, a live supervisor
keeps its guest, and that guest is not re-checked. The next create,
cache hit, and warm-pool adoption decision use the policy loaded at
start.

## Troubleshooting

`kubectl get pod -o jsonpath='{.status.phase}{" "}{.status.reason}{" "}{.status.message}{"\n"}'`
prints the phase, the reason, and the message. `kubectl describe pod`
shows the same reason on the pod and on container 0's terminated
state (exit code 1), plus Warning events. The message is one line:
newlines are dropped, and it is capped at 1024 characters.

Two Warning events are recorded for a terminal policy failure. The
first uses the policy reason. The second uses reason `Failed`. Both
carry the message.

### `ImageSignatureInvalid`

The rule said `verify`, and the signature for that digest is missing
or bad. The pull is not retried.

| Message contains | Meaning |
|---|---|
| `no cosign signature for sha256:` | No usable `.sig` tag and no usable referrer. Sign that digest, or the registry did not return the signature object. |
| `signature does not match a trusted key` | A signature was found and none of the rule's keys verify it. The key was rotated, the image was signed by a different key, or the signature is Ed25519ph (Cosign 3's default for an Ed25519 key). |
| `signature is for manifest` | The payload's `docker-manifest-digest` is a different manifest. The tag moved, or the `.sig` tag was copied onto the wrong digest. |
| `signature is for repository` | `docker-reference` names another repository. |
| `is not a cosign image signature` | `critical.type` is not `cosign container image signature`. |
| `signature payload is not cosign simple signing` | The layer is not the simple-signing JSON. |
| `names a different manifest` | The `.sig` tag's manifest subject is a different digest. Referrers are not tried. |
| `has no simple-signing payload` | The `.sig` manifest has no simple-signing layer. |
| `is not sha256` | The manifest digest algorithm is not sha256. |
| `no signed manifest digest` | Cache hit, and `provenance.json` has an empty `manifestDigest`. |
| `is too large` | The signature manifest, referrers index, or payload exceeds the cap above. |

A fresh pull's message is wrapped as
`load image "<ref>": pull <ref>: …`. A cache hit omits the `pull`
segment: `load image "<ref>": cached image <ref> has no signed manifest digest`.

On the registry, list the tag `sha256-<hex>.sig` for the digest in
`provenance.json` (or the digest `crane digest` prints for the tag the
pod used). Confirm the layer annotation
`dev.cosignproject.cosign/signature` and that `cosign verify --key
<pub> --insecure-ignore-tlog=true` succeeds for that digest. Then
confirm the policy rule that matches this repository still lists that
public key, and restart the node after any policy edit.

### `ImagePolicyDenied`

The policy refused the reference without accepting a signature. The
pull is not retried. Layers are not downloaded. A cache hit still
leaves the committed tree on disk.

| Message contains | Meaning |
|---|---|
| `image policy denied <ref>` | The matching rule is `deny`, or no rule matched and `defaultAction` is `deny`. |
| `image policy requires a digest for <ref>` | The matching rule is `verify` with `requireDigest: true`, and the pod image is a tag. Change the pod to `name@sha256:…`. |
| `image policy failed to load` / `image policy:` | The engine was constructed with a path that no longer loads. Normal startup exits before this, in `Validate`. |
| `image policy is set but image pull is not configured` | A policy path is set and this process has no puller. |
| `puller cannot verify cached images` | A policy path is set and the puller has no `VerifyCached`. The stock `image.Manager` has it. |

`ImagePolicyDenied` on a tag you intended to allow is a rule-match
problem. Compare the normalized repository (Docker Hub library prefix
included) with `prefix` / `registry` / `repository`. The longest prefix
wins.

### Retries, startup, and slots

A transport error fetching the signature (for example `fetch image
signature for sha256:…: connection reset by peer`) is not one of the
two reasons. The pod stays `Pending`, reason `BackOff`, message
`back-off … retrying image pull: …`. A 401 or 403 on the referrers
route is `image signature: unauthorized` or `image signature:
forbidden`. Those words make the pull permanent, so the pod fails with
reason `Failed` rather than `ImageSignatureInvalid`. Fix the pull
credentials. A signature fetch uses the same registry credential as
the image.

Startup errors are printed by the command and land in
`/var/log/darwin-node/stderr.log` when the stock launchd plist is
installed. launchd `KeepAlive` restarts the job. Typical text:

- `image policy: open …: no such file or directory`
- `image policy: empty file`
- `image policy: larger than 1048576 bytes`
- `image policy: multiple documents`
- `image policy: defaultAction must be allow or deny`
- `image policy: rule 0: …` (rules are numbered from 0)
- `image policy: rule 0: key 0: read key <joined path>: …`
- `image policy: rule 0: key 0: no PUBLIC KEY block`
- `image policy: rule 0: key 0: ECDSA key must be P-256`
- `image policy: more than 128 rules`
- `image policy: rule 0: more than 16 public keys`

After a `Failed` pod, confirm the slot was not taken:
`kubectl describe node` and the node's VM capacity. A policy failure
does not leave `<cache>/image-partial/<key>` behind. It also does not
delete `<cache>/images/<key>`.

## Key rotation

Add the new `PUBLIC KEY` beside the old one in the same `verify` rule
and restart the node. One matching key is enough, so images signed by
either key pull. Sign new manifests with the new key. When nothing
still needs the old key, remove it and restart. A cache whose
`manifestDigest` is not signed by a key that remains fails with
`ImageSignatureInvalid`. The committed files stay on disk. The pod
fails instead of deleting them.

Keep the key list at or below 16 public keys. A restart is required
for the file change to load. See the running-guest paragraph above for
what that restart does to a VM that is already up.

## Helm

`deploy/helm/darwin-node` does not run the node and has no pod spec, so
it cannot mount a file or append `--image-policy` to a container. The
chart renders a ConfigMap when `imagePolicy.enabled` is `true`. The
default is `false`, and a disabled policy renders nothing.

| Value | Default | Role |
|---|---|---|
| `imagePolicy.enabled` | `false` | Render the ConfigMap |
| `imagePolicy.name` | `darwin-node-image-policy` | ConfigMap name |
| `imagePolicy.mountPath` | `/etc/darwin-node/image-policy.yaml` | Annotation `darwin.node/mount-path`, and the path the notes tell you to copy onto |
| `imagePolicy.policy` | `""` | ConfigMap `data.policy.yaml` |

```bash
helm upgrade --install darwin-node deploy/helm/darwin-node \
  --set imagePolicy.enabled=true \
  --set-file imagePolicy.policy=./policy.yaml
```

`helm install` NOTES, when the value is enabled, say to copy
`policy.yaml` to `imagePolicy.mountPath` on the Mac and to start
darwin-node with `--image-policy` set to that path. The copy is:

```bash
kubectl -n <namespace> get configmap darwin-node-image-policy \
  -o jsonpath='{.data.policy\.yaml}' \
  > /etc/darwin-node/image-policy.yaml
```

Then put the flag or `DARWIN_NODE_IMAGE_POLICY` on the launchd job, as
in the schema section, and restart the job.

An inline `pem` key is inside `policy.yaml` and arrives with that
copy. A `path` key is not in the ConfigMap. Copy each public key file
to the path the policy names, next to `image-policy.yaml` when the
path is relative. An empty `imagePolicy.policy` still renders a
ConfigMap, and the node refuses to start on an empty file.

## What this check leaves out

- Keyless signing, Fulcio certificates, and Rekor or any other
  transparency log. They are not contacted, and a keyless signature
  does not satisfy `verify`.
- Trust inside the guest. The check chooses which disk the host boots.
- A local bake. Cluster mode rejects host paths. Standalone mode boots
  them without this check.
- A person who can write the node's cache directory. The directory is
  mode 0700. Re-checking `manifestDigest` stops a policy change from
  being skipped. It does not stop a host user who rewrites both the
  image files and `provenance.json`.
- RSA keys, ECDSA curves other than P-256, and Ed25519ph.
- A Sigstore bundle (`application/vnd.dev.sigstore.bundle`), which is
  what Cosign 3 publishes when `--new-bundle-format` is left at its
  default.
- An already-running VM, until the next create after the process that
  loaded the new policy has started.

## Hardware

An end-to-end boot of a signed image on a Mac has not been run. The
pull, the policy decision, the pod failure reasons, the unused slot,
and the SimVZ path that starts no VM are covered by the in-process
registry tests (`pkg/image`, `pkg/imagepolicy`, `pkg/engine`). GitHub
runners cannot boot Virtualization.framework. A green CI job is not
that hardware pass. The signature decision itself happens before
`Start`, so it does not depend on the framework. What is still open is
a signed image booting through the real `vz` runtime on a Mac Mini.
See [HARDWARE_VALIDATION.md](HARDWARE_VALIDATION.md).
