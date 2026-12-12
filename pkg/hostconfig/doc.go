// Package hostconfig fingerprints the host state an external reconciler
// can put back without a drain: the running binary, the supervisor
// binary and wire major, the guest protocol range, normalised launchd
// plists, the pf anchor, allowlisted pmset/sysctl/softwareupdate/mdutil
// readings, and normalised agent flags.
//
// The fingerprint is SHA-256 over RFC 8785-style canonical JSON (sorted
// object keys, no insignificant whitespace, no HTML escaping). Integers
// are the only numbers emitted. Node name, serial, platform UUID,
// addresses, certificates, tokens, pull secrets, and cache contents are
// not fields of that JSON.
//
// Host OS build and product version are reported beside the fingerprint
// for drain-gated labels. They are not hashed. A Virtualization.framework
// entitlement hash is not collected here.
//
// TODO(hardware-pending): hash the codesign entitlements of the running
// binary when that read is cheap and stable on a Mac Mini. Until then
// the entitlement hash is omitted from the fingerprint and from node
// labels. The darwin prober's pmset, sysctl, softwareupdate, and mdutil
// readings are also hardware-pending: Linux and unit tests inject Probe.
package hostconfig
