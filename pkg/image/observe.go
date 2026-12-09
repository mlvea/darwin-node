package image

import (
	"sync"
	"sync/atomic"
	"time"
)

// Cache lookup results. hit_snapshot is a committed cache that passed
// authorize and verify. hit_warm is a warm-pool adopt and is recorded by
// the engine, not by Pull. miss_pull is a singleflight download, including
// one that later fails. Joiners of that flight are not counted again.
const (
	CacheHitSnapshot = "hit_snapshot"
	CacheHitWarm     = "hit_warm"
	CacheMissPull    = "miss_pull"
)

// pullObserver receives one sample per singleflight pull, including a
// pull that fails. Cache hits do not call it. main installs the
// Prometheus observer; tests replace it.
var pullObserver atomic.Value

func init() {
	pullObserver.Store(func(time.Duration, error) {})
}

// SetPullObserver installs fn. A nil fn clears the hook. The hook must
// not block: it runs on the pull goroutine before waiters are released.
func SetPullObserver(fn func(time.Duration, error)) {
	if fn == nil {
		fn = func(time.Duration, error) {}
	}
	pullObserver.Store(fn)
}

func notePull(d time.Duration, err error) {
	pullObserver.Load().(func(time.Duration, error))(d, err)
}

// cacheObserver receives one cache-lookup result. Cache hits do not call
// notePull, so pull duration stays a measure of downloads only.
var cacheObserver atomic.Value

func init() {
	cacheObserver.Store(func(string) {})
}

// SetCacheObserver installs fn. A nil fn clears the hook. The hook must
// not block: it runs on the pull goroutine.
func SetCacheObserver(fn func(result string)) {
	if fn == nil {
		fn = func(string) {}
	}
	cacheObserver.Store(fn)
}

const cacheLookupRememberMax = 256

var (
	cacheMu      sync.Mutex
	cacheLookups = map[string]string{}
)

// noteCacheLookup remembers ref and notifies the observer. An empty ref
// still notifies, so a caller can count the result without a key.
func noteCacheLookup(ref, result string) {
	rememberCacheLookup(ref, result)
	cacheObserver.Load().(func(string))(result)
}

func rememberCacheLookup(ref, result string) {
	if ref == "" {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cacheLookups) >= cacheLookupRememberMax {
		for k := range cacheLookups {
			delete(cacheLookups, k)
			break
		}
	}
	cacheLookups[ref] = result
}

// LastCacheLookup is the most recent result recorded for ref. It is empty
// when this process has not looked up ref. The engine uses it to tell a
// fetched image from a snapshot hit after Pull returns.
func LastCacheLookup(ref string) string {
	if ref == "" {
		return ""
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	return cacheLookups[ref]
}
