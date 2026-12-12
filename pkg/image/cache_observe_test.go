package image

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestCacheHitSnapshotDoesNotRecordPullDuration(t *testing.T) {
	var lookups []string
	var pulls int
	SetCacheObserver(func(result string) { lookups = append(lookups, result) })
	SetPullObserver(func(time.Duration, error) { pulls++ })
	t.Cleanup(func() {
		SetCacheObserver(nil)
		SetPullObserver(nil)
	})

	host, _ := manifestHead(t, func(*http.Request) bool { return true })
	ref := host + "/team/macos:v1"
	root := t.TempDir()
	plantCommitted(t, CacheDir(root, ref), "PUBLIC")
	m := NewManager(root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.Pull(ctx, ref, RegistryCreds{}, false); err != nil {
		t.Fatal(err)
	}
	if len(lookups) != 1 || lookups[0] != CacheHitSnapshot {
		t.Fatalf("lookups %v, want one %s", lookups, CacheHitSnapshot)
	}
	if pulls != 0 {
		t.Fatalf("cache hit recorded %d pull-duration samples", pulls)
	}
	if LastCacheLookup(ref) != CacheHitSnapshot {
		t.Fatalf("remembered %q", LastCacheLookup(ref))
	}
}

func TestRejectedCacheIsNotAHitOrAMiss(t *testing.T) {
	var lookups []string
	SetCacheObserver(func(result string) { lookups = append(lookups, result) })
	t.Cleanup(func() { SetCacheObserver(nil) })

	host, _ := manifestHead(t, func(*http.Request) bool { return false })
	ref := host + "/team/macos:v1"
	root := t.TempDir()
	plantCommitted(t, CacheDir(root, ref), "PRIVATE")
	m := NewManager(root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.Pull(ctx, ref, RegistryCreds{}, false); err == nil {
		t.Fatal("anonymous pull served a private cache")
	}
	if len(lookups) != 0 {
		t.Fatalf("rejected cache counted %v", lookups)
	}
}

func TestCacheMissRecordsLookupAndPullDuration(t *testing.T) {
	lookups := make(chan string, 4)
	pulls := make(chan struct{}, 1)
	SetCacheObserver(func(result string) { lookups <- result })
	SetPullObserver(func(time.Duration, error) { pulls <- struct{}{} })
	t.Cleanup(func() {
		SetCacheObserver(nil)
		SetPullObserver(nil)
	})

	host, _ := manifestHead(t, func(*http.Request) bool { return false })
	m := NewManager(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref := host + "/team/macos:missing"
	if _, err := m.Pull(ctx, ref, RegistryCreds{}, false); err == nil {
		t.Fatal("missing image pulled")
	}
	select {
	case got := <-lookups:
		if got != CacheMissPull {
			t.Fatalf("lookup %s, want %s", got, CacheMissPull)
		}
	default:
		t.Fatal("miss was not recorded")
	}
	select {
	case <-pulls:
	case <-time.After(2 * time.Second):
		t.Fatal("miss did not record pull duration")
	}
	if LastCacheLookup(ref) != CacheMissPull {
		t.Fatalf("remembered %q", LastCacheLookup(ref))
	}
}
