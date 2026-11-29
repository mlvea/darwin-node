//go:build !integration

package main

import (
	"os"
	"strings"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestMain(m *testing.M) {
	// The process default reserves 12Gi and caps each slot at 18Gi.
	// Validate compares that with host RAM. Assume the 48Gi Mac Mini so
	// a smaller CI runner does not reject the defaults.
	restore := dnconfig.SetPhysicalMemoryReader(func() (uint64, error) {
		return 48 << 30, nil
	})
	code := m.Run()
	restore()
	os.Exit(code)
}

func TestSlotMemoryCapFlagBeatsEnv(t *testing.T) {
	cfg, err := resolveForTest(t, map[string]string{
		"DARWIN_NODE_SLOT_MEMORY_CAP": "10Gi",
	}, []string{"--slot-memory-cap", "16Gi"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SlotMemoryCap.Cmp(resource.MustParse("16Gi")) != 0 {
		t.Fatalf("cap %s, want the flag value 16Gi", cfg.SlotMemoryCap.String())
	}
}

func TestSlotMemoryCapEnvWhenFlagOmitted(t *testing.T) {
	cfg, err := resolveForTest(t, map[string]string{
		"DARWIN_NODE_SLOT_MEMORY_CAP": "10Gi",
		"DARWIN_NODE_VZ_TRACE_OUT":    "/tmp/vz.jsonl",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SlotMemoryCap.Cmp(resource.MustParse("10Gi")) != 0 {
		t.Fatalf("cap %s", cfg.SlotMemoryCap.String())
	}
	if cfg.VZTraceOut != "/tmp/vz.jsonl" {
		t.Fatalf("trace %q", cfg.VZTraceOut)
	}
}

func TestMemoryBudgetFlagRejectsHost(t *testing.T) {
	_, err := resolveForTest(t, nil, []string{"--reserved-memory", "40Gi", "--slot-memory-cap", "18Gi"})
	if err == nil || !strings.Contains(err.Error(), "exceeds physical RAM") {
		t.Fatalf("err %v, want the budget rejected", err)
	}
}

func TestTraceFlagBeatsEnv(t *testing.T) {
	cfg, err := resolveForTest(t, map[string]string{
		"DARWIN_NODE_VZ_TRACE_OUT": "/tmp/from-env.jsonl",
	}, []string{"--vz-trace-out", "/tmp/from-flag.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.VZTraceOut != "/tmp/from-flag.jsonl" {
		t.Fatalf("trace %q", cfg.VZTraceOut)
	}
}
