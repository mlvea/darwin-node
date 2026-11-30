package netpolicy

import "time"

// DefaultDebounce is how long Compiler waits after the last watch event
// before it compiles. Bursts of EndpointSlice updates become one snapshot.
const DefaultDebounce = 50 * time.Millisecond

// Options tunes Compile and Compiler.
//
// ClusterDomain defaults to cluster.local. Debounce defaults to
// DefaultDebounce when it is not positive. NodeName limits Compiler to
// pods whose spec.nodeName matches; Compile ignores it.
//
// OnCompiled runs after each pod is considered. emitted is false when the
// hash matched the previous snapshot and nothing was sent. OnCycle runs
// once per debounced pass with the number of pods compiled. OnError
// receives lister failures. All three may be nil.
type Options struct {
	ClusterDomain string
	NodeName      string
	Debounce      time.Duration
	OnCompiled    func(snap Snapshot, emitted bool)
	OnCycle       func(pods int)
	OnError       func(error)
}
