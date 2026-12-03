package supervisor

import (
	"errors"
	"strings"
	"sync/atomic"
)

// adoptFailureHook receives a bounded reason when Adopt or Recover fails.
// The observability package installs it. A nil hook drops the event.
var adoptFailureHook atomic.Value // func(string)

// SetAdoptFailureHook installs fn. A nil fn clears the hook. Tests that
// set a hook must clear it before they return.
func SetAdoptFailureHook(fn func(reason string)) {
	if fn == nil {
		adoptFailureHook.Store(func(string) {})
		return
	}
	adoptFailureHook.Store(fn)
}

// NoteAdoptFailure counts one supervisor Adopt or Recover failure.
// ErrHostBootChanged is included: callers that treat a host reboot as
// expected should not call this.
func NoteAdoptFailure(err error) {
	if err == nil {
		return
	}
	v := adoptFailureHook.Load()
	if v == nil {
		return
	}
	fn, ok := v.(func(string))
	if !ok || fn == nil {
		return
	}
	fn(classifyAdoptFailure(err))
}

func classifyAdoptFailure(err error) string {
	switch {
	case errors.Is(err, ErrHostBootChanged):
		return "host_boot"
	case errors.Is(err, ErrProcGone):
		return "proc_gone"
	case errors.Is(err, ErrFence):
		return "fence"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "attach"):
		return "attach"
	case strings.Contains(msg, "inspect"):
		return "inspect"
	case strings.Contains(msg, "watch"):
		return "watch"
	case strings.Contains(msg, "skew"), strings.Contains(msg, "wire major"):
		return "skew"
	case strings.Contains(msg, "lost"):
		return "lost"
	case strings.Contains(msg, "dial"), strings.Contains(msg, "connect"), strings.Contains(msg, "socket"):
		return "dial"
	case strings.Contains(msg, "lease"):
		return "lease"
	default:
		return "other"
	}
}
