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
package hwgate
