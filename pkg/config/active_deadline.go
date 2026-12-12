package config

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// EnvMaxActiveDeadline is the node-wide ceiling for
	// spec.activeDeadlineSeconds. An empty value leaves the default.
	// Zero disables the ceiling. The flag is --max-active-deadline.
	EnvMaxActiveDeadline = "DARWIN_NODE_MAX_ACTIVE_DEADLINE"

	// DefaultMaxActiveDeadline is ninety minutes. A pod whose spec omits
	// activeDeadlineSeconds, or sets a larger value, is stopped at this
	// bound so a wedged build cannot hold a VM slot forever.
	DefaultMaxActiveDeadline = 90 * time.Minute
)

// DefaultMaxActiveDeadlineSeconds is the ceiling the admission manifests
// write into spec.activeDeadlineSeconds. It matches DefaultMaxActiveDeadline.
const DefaultMaxActiveDeadlineSeconds int64 = int64(DefaultMaxActiveDeadline / time.Second)

// The ceiling is not a field of Config. pkg/config/config.go stays free of
// this knob so other changes there do not collide with it. The value is
// process-wide: one node agent, one ceiling. MergeEnv resets it from the
// environment, and the flag's Set replaces that.
var (
	ceilingMu sync.RWMutex
	ceiling   = DefaultMaxActiveDeadline
)

// MaxActiveDeadline is the ceiling enforced for every pod on this process.
// Zero means spec.activeDeadlineSeconds is used as written and an unset
// spec has no deadline.
func MaxActiveDeadline() time.Duration {
	ceilingMu.RLock()
	defer ceilingMu.RUnlock()
	return ceiling
}

// SetMaxActiveDeadline installs the ceiling. A negative duration is stored
// as zero, which disables the ceiling. Tests restore the previous value.
func SetMaxActiveDeadline(d time.Duration) {
	if d < 0 {
		d = 0
	}
	ceilingMu.Lock()
	ceiling = d
	ceilingMu.Unlock()
}

// ParseMaxActiveDeadline parses a Go duration such as 90m or 0. Empty is
// the default. Negative is rejected.
func ParseMaxActiveDeadline(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return DefaultMaxActiveDeadline, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", EnvMaxActiveDeadline, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s: negative duration %s", EnvMaxActiveDeadline, d)
	}
	return d, nil
}

// mergeActiveDeadlineEnv applies DARWIN_NODE_MAX_ACTIVE_DEADLINE. An unset
// or empty variable restores the default so a previous test value does not
// stick to the next command. MergeEnv calls this before flags are bound.
func (c *Config) mergeActiveDeadlineEnv() error {
	if c == nil {
		return fmt.Errorf("nil config")
	}
	d := DefaultMaxActiveDeadline
	if v, ok := os.LookupEnv(EnvMaxActiveDeadline); ok && strings.TrimSpace(v) != "" {
		parsed, err := ParseMaxActiveDeadline(v)
		if err != nil {
			return err
		}
		d = parsed
	}
	SetMaxActiveDeadline(d)
	return nil
}
