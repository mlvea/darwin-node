// Package hwgate is the pull-based Mac Mini gate for darwin-node.
//
// Files without a build tag parse thresholds, preflight text, and the
// gate script. They run in ordinary CI. The checks that talk to a Mac
// (codesign, pmset, diskutil, launchctl, real VZ guests) are built with
//
//	darwin && hwgate
//
// and are not part of go test ./... . scripts/hw-gate.sh is how an
// operator runs them on a personal Apple-silicon Mac. There is no
// GitHub self-hosted runner.
//
// TestHW_MultiTenantNetworkIsolation scores a JSON result. The guest
// probe that produces one slot of that result is guest-net-probe.sh.
// Parsing, thresholds, and frame encode/decode run on Linux. A real
// Virtualization.framework attachment does not.
package hwgate
