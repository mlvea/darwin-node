# Image signing

darwin-node can require a keyed [cosign](https://github.com/sigstore/cosign)
signature over the resolved OCI manifest before it downloads layers or
takes a VM slot. The check is off until a policy file is configured.
With no file, pull behaviour is unchanged: admission still decides which
repository names may run, and any tag in an admitted repository can boot.

## Threat

Pod images are OCI artifacts (`disk.img`, `aux.img`, `config.json`)
pulled from a registry. Before this check, anyone who can push a tag in
an admitted repository can boot an arbitrary guest on the node. The
signature check closes that path for repositories the policy marks
`verify`: the node accepts a manifest only when a trusted public key
signed that exact digest.

The signature is checked before any layer is copied and before a slot
is taken. A cache hit re-checks the manifest digest recorded in
`provenance.json`, so removing a key or turning a rule from allow to
verify is not skipped by an image that is already on disk. A delta
artifact is checked on the target manifest. The base is checked only
when its own reference matches a verify rule.

## What is verified

Keyed cosign simple-signing payloads, offline:

- The signature tag `sha256-<hex>.sig` (the colon in `sha256:<hex>`
  becomes a dash), and
- OCI 1.1 referrers whose `artifactType` is
  `application/vnd.dev.cosign.artifact.sig.v1+json`.

The payload must be the cosign simple-signing document. Its
`docker-manifest-digest` must be the resolved manifest, and its
`docker-reference` must name the same repository (a tag in that field
is ignored). ECDSA P-256 signatures are ASN.1 over SHA-256. Ed25519
signatures are raw. The public keys are PKIX `PUBLIC KEY` PEM. One
matching key is enough.

Verification uses the Go standard library. The node does not import
cosign or sigstore-go, because those modules pull Fulcio, Rekor, and
TUF, which this check does not use.

A registry error while fetching the signature (connection reset, 5xx)
is a normal pull error and is retried. A missing signature, a signature
for a different digest, or a signature that does not match a trusted
key fails the pod with reason `ImageSignatureInvalid`. A rule that
refuses the reference, including `requireDigest` on a tag, fails it
with `ImagePolicyDenied`. Both are terminal for that digest: the slot
is not taken, and the partial pull directory is removed. The committed
cache is left in place when a later policy rejects it.

## Policy

`--image-policy` (environment `DARWIN_NODE_IMAGE_POLICY`) is a YAML or
JSON file. The process refuses to start if the file is malformed or a
key cannot be read. An empty flag allows every admitted image.

```yaml
defaultAction: deny
requireDigest: false
rules:
  - prefix: ghcr.io/org/macos
    action: verify
    requireDigest: true
    keys:
      - |
        -----BEGIN PUBLIC KEY-----
        ...
        -----END PUBLIC KEY-----
      - path: keys/org.pub
  - registry: ghcr.io
    repository: org/ci
    action: allow
```

`defaultAction` is `allow` or `deny` and is required. It applies when
no rule matches. `requireDigest` rejects tag-only references after the
manifest is resolved; a rule's `requireDigest` overrides the policy.
A prefix with no slash is a registry host (`ghcr.io`, `127.0.0.1:5000`).
A prefix with a slash is a repository path, normalized the same way
image names are (`macos` on Docker Hub is `docker.io/library/macos`).
The longest matching prefix wins. Equal lengths keep the earlier rule.
`*` is not a glob. A match stops at a path boundary, so `ghcr.io/org`
does not match `ghcr.io/org2`.

`action` is `verify`, `allow`, or `deny`. An empty action with keys
means verify. `allow` and `deny` must not list keys. A key is a PEM
string, `{pem: ...}`, or `{path: ...}`. Relative paths are resolved
next to the policy file. Several `PUBLIC KEY` blocks in one PEM are
all trusted. Only ECDSA P-256 and Ed25519 are accepted.

Set `registry` and `repository` instead of `prefix` when that reads
more clearly. Do not set both.

## Signing with cosign

Sign the digest, not the moving tag. `--tlog-upload=false` keeps the
signature offline. Rekor is not consulted.

```bash
cosign generate-key-pair

DIGEST=$(crane digest ghcr.io/org/macos:15)
cosign sign --key cosign.key --tlog-upload=false --yes \
  ghcr.io/org/macos@${DIGEST}

cosign verify --key cosign.pub --insecure-ignore-tlog=true \
  ghcr.io/org/macos@${DIGEST}
```

To publish the signature as an OCI referrer instead of the `.sig` tag:

```bash
cosign sign --key cosign.key --tlog-upload=false --yes \
  --registry-referrers-mode oci-1-1 \
  ghcr.io/org/macos@${DIGEST}
```

This matches cosign's keyed simple-signing payload (the `.sig` tag and
referrers `cosign sign --key` writes). It does not accept a Sigstore
bundle or a DSSE envelope.

Put `cosign.pub` in the policy and restart the node. The file is read
at process start.

## Key rotation

Add the new public key beside the old one and restart. Sign new
manifests with the new key. When nothing still needs the old key,
remove it and restart. A cache whose recorded digest is not signed by
a key that remains is not booted. The committed files stay on disk;
the pod fails instead of deleting them.

A restart does not stop a guest that is already running. The next
create, including a cache hit and a warm-pool adoption, uses the new
policy.

## Helm

`deploy/helm/darwin-node` can render a ConfigMap when
`imagePolicy.enabled` is true. The agent is not a pod in the cluster,
so the chart does not mount the file. Copy `policy.yaml` to
`imagePolicy.mountPath` on the Mac and pass `--image-policy`. The
default is off.

## What this does not cover

- Keyless signing, Fulcio certificates, and Rekor or any other
  transparency log. Those can be a later policy mode. They are not
  required and are not contacted.
- Trust inside the guest. The check decides which disk the host boots.
  It does not constrain what that guest trusts after boot.
- A local bake (a directory path, not a registry image). Cluster mode
  already rejects those paths.
- A person who can write the node's cache directory. `provenance.json`
  and the files live on the host; the directory is mode 0700. The
  re-check stops a policy change from being skipped. It does not stop
  a host user who rewrites both the files and the lockfile.
- An already-running VM. Changing the policy takes effect for later
  creates, after the process restarts.
