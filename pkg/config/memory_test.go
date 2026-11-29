package config

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestDefaultMemoryBudgetFits48GiHost(t *testing.T) {
	c := Default()
	if c.ReservedMemory.Cmp(resource.MustParse("12Gi")) != 0 {
		t.Fatalf("reserved memory %s, want 12Gi", c.ReservedMemory.String())
	}
	if c.SlotMemoryCap.Cmp(resource.MustParse("18Gi")) != 0 {
		t.Fatalf("slot memory cap %s, want 18Gi", c.SlotMemoryCap.String())
	}
	if err := memoryBudgetError(c.ReservedMemory, c.SlotMemoryCap, 48<<30); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryBudgetRejectsWhenReservePlusTwoCapsExceedsRAM(t *testing.T) {
	c := Default()
	err := memoryBudgetError(c.ReservedMemory, c.SlotMemoryCap, 32<<30)
	if err == nil {
		t.Fatal("12Gi + 2*18Gi was accepted on a 32Gi host")
	}
	if !strings.Contains(err.Error(), "12Gi") || !strings.Contains(err.Error(), "18Gi") {
		t.Fatalf("err %v, want the reserve and the per-slot cap", err)
	}
	over := resource.MustParse("20Gi")
	if err := memoryBudgetError(resource.MustParse("12Gi"), over, 48<<30); err == nil {
		t.Fatal("12Gi + 2*20Gi was accepted on a 48Gi host")
	}
}

func TestSlotMemoryCapEnv(t *testing.T) {
	t.Setenv("DARWIN_NODE_SSH_PASSWORD", "")
	t.Setenv("VZ_SSH_PASSWORD", "")
	t.Setenv("DARWIN_NODE_SLOT_MEMORY_CAP", "10Gi")
	t.Setenv("DARWIN_NODE_RESERVED_MEMORY", "8Gi")
	c := Default()
	if err := c.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if c.SlotMemoryCap.Cmp(resource.MustParse("10Gi")) != 0 {
		t.Fatalf("cap %s", c.SlotMemoryCap.String())
	}
	if c.ReservedMemory.Cmp(resource.MustParse("8Gi")) != 0 {
		t.Fatalf("reserved %s", c.ReservedMemory.String())
	}
	if err := memoryBudgetError(c.ReservedMemory, c.SlotMemoryCap, 48<<30); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DARWIN_NODE_SLOT_MEMORY_CAP", "0")
	c = Default()
	if err := c.MergeEnv(); err == nil {
		t.Fatal("zero slot memory cap was accepted")
	}
}

func TestValidateUsesPhysicalMemoryReader(t *testing.T) {
	restore := SetPhysicalMemoryReader(func() (uint64, error) {
		return 16 << 30, nil
	})
	defer restore()
	c := Default()
	if err := c.Validate(); err == nil {
		t.Fatal("default 12Gi + 2*18Gi was accepted on a 16Gi host")
	}
}
