package config

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

const DefaultHostConfigInterval = 5 * time.Minute

// Rollout is the canary ring and the host-config probe interval. It is
// not a field of Config: that struct stays the virtual-kubelet settings.
type Rollout struct {
	Ring               string
	HostConfigInterval time.Duration
	LaunchdPlists      []string
	PfAnchor           string
	SupervisorBinary   string
}

// DefaultRollout leaves the ring unset and recomputes every 5 minutes.
func DefaultRollout() Rollout {
	return Rollout{HostConfigInterval: DefaultHostConfigInterval}
}

// MergeEnv overlays DARWIN_NODE_ROLLOUT_RING, DARWIN_NODE_HOST_CONFIG_INTERVAL,
// DARWIN_NODE_LAUNCHD_PLISTS (comma-separated), DARWIN_NODE_PF_ANCHOR, and
// DARWIN_NODE_SUPERVISOR_BINARY. An empty variable leaves the current value.
func (r *Rollout) MergeEnv() error {
	if r == nil {
		return fmt.Errorf("nil rollout config")
	}
	if v := os.Getenv("DARWIN_NODE_ROLLOUT_RING"); v != "" {
		r.Ring = v
	}
	if v := os.Getenv("DARWIN_NODE_HOST_CONFIG_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("DARWIN_NODE_HOST_CONFIG_INTERVAL: %w", err)
		}
		r.HostConfigInterval = d
	}
	if v := os.Getenv("DARWIN_NODE_LAUNCHD_PLISTS"); v != "" {
		r.LaunchdPlists = splitList(v)
	}
	if v := os.Getenv("DARWIN_NODE_PF_ANCHOR"); v != "" {
		r.PfAnchor = v
	}
	if v := os.Getenv("DARWIN_NODE_SUPERVISOR_BINARY"); v != "" {
		r.SupervisorBinary = v
	}
	return nil
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Normalize lowercases the ring. It does not invent an interval: zero is
// rejected by Validate so an explicit 0s cannot pass as the default.
func (r *Rollout) Normalize() {
	if r == nil {
		return
	}
	r.Ring = strings.ToLower(strings.TrimSpace(r.Ring))
	r.PfAnchor = strings.TrimSpace(r.PfAnchor)
	r.SupervisorBinary = strings.TrimSpace(r.SupervisorBinary)
}

// Validate accepts an empty ring or canary, early, or stable, and a
// positive host-config interval.
func (r *Rollout) Validate() error {
	if r == nil {
		return fmt.Errorf("nil rollout config")
	}
	r.Normalize()
	switch r.Ring {
	case "", "canary", "early", "stable":
	default:
		return fmt.Errorf("rollout ring must be canary, early, or stable, got %q", r.Ring)
	}
	if r.HostConfigInterval <= 0 {
		return fmt.Errorf("host config interval must be positive, got %s", r.HostConfigInterval)
	}
	return nil
}

type rolloutCtxKey struct{}

// WithRollout returns a context carrying r.
func WithRollout(ctx context.Context, r Rollout) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, rolloutCtxKey{}, r)
}

// RolloutFrom returns the rollout config on ctx, or the defaults.
func RolloutFrom(ctx context.Context) Rollout {
	if ctx == nil {
		return DefaultRollout()
	}
	r, ok := ctx.Value(rolloutCtxKey{}).(Rollout)
	if !ok {
		return DefaultRollout()
	}
	return r
}
