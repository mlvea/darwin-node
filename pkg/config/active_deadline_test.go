package config

import (
	"testing"
	"time"
)

func TestParseMaxActiveDeadline(t *testing.T) {
	got, err := ParseMaxActiveDeadline("")
	if err != nil || got != DefaultMaxActiveDeadline {
		t.Fatalf("empty: %s %v", got, err)
	}
	got, err = ParseMaxActiveDeadline("90m")
	if err != nil || got != 90*time.Minute {
		t.Fatalf("90m: %s %v", got, err)
	}
	got, err = ParseMaxActiveDeadline("0")
	if err != nil || got != 0 {
		t.Fatalf("zero: %s %v", got, err)
	}
	if _, err := ParseMaxActiveDeadline("-1s"); err == nil {
		t.Fatal("negative duration accepted")
	}
	if _, err := ParseMaxActiveDeadline("soon"); err == nil {
		t.Fatal("malformed duration accepted")
	}
}

func TestMergeActiveDeadlineEnv(t *testing.T) {
	prev := MaxActiveDeadline()
	t.Cleanup(func() { SetMaxActiveDeadline(prev) })

	t.Setenv(EnvMaxActiveDeadline, "15m")
	cfg := Default()
	if err := cfg.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if MaxActiveDeadline() != 15*time.Minute {
		t.Fatalf("ceiling %s, want 15m from the environment", MaxActiveDeadline())
	}

	t.Setenv(EnvMaxActiveDeadline, "0")
	if err := cfg.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if MaxActiveDeadline() != 0 {
		t.Fatalf("ceiling %s, want 0 (disabled)", MaxActiveDeadline())
	}

	t.Setenv(EnvMaxActiveDeadline, "")
	if err := cfg.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if MaxActiveDeadline() != DefaultMaxActiveDeadline {
		t.Fatalf("empty env left %s, want the default", MaxActiveDeadline())
	}

	t.Setenv(EnvMaxActiveDeadline, "nope")
	if err := cfg.MergeEnv(); err == nil {
		t.Fatal("malformed DARWIN_NODE_MAX_ACTIVE_DEADLINE accepted")
	}
}
