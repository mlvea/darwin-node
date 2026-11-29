package config

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// DefaultReservedMemoryBytes is the host RAM withheld from Allocatable
	// on the 48 GiB Mac Mini (system and kube-reserved).
	DefaultReservedMemoryBytes int64 = 12 << 30
	// DefaultSlotMemoryCapBytes is the maximum guest RAM of one of the two slots.
	DefaultSlotMemoryCapBytes int64 = 18 << 30
)

// errPhysicalMemoryUnavailable is returned where hw.memsize cannot be read.
var errPhysicalMemoryUnavailable = errors.New("physical memory unavailable")

var (
	physMu         sync.Mutex
	physicalMemory = readPhysicalMemory
)

// SetPhysicalMemoryReader replaces the host RAM probe. Tests use it so
// Validate does not depend on the machine running the test. The returned
// function restores the previous probe.
func SetPhysicalMemoryReader(fn func() (uint64, error)) (restore func()) {
	if fn == nil {
		panic("nil physical memory reader")
	}
	physMu.Lock()
	prev := physicalMemory
	physicalMemory = fn
	physMu.Unlock()
	return func() {
		physMu.Lock()
		physicalMemory = prev
		physMu.Unlock()
	}
}

func currentPhysicalMemory() (uint64, error) {
	physMu.Lock()
	fn := physicalMemory
	physMu.Unlock()
	if fn == nil {
		return 0, errPhysicalMemoryUnavailable
	}
	return fn()
}

func readPhysicalMemory() (uint64, error) {
	if runtime.GOOS != "darwin" {
		return 0, errPhysicalMemoryUnavailable
	}
	return readHWMemsize()
}

func (c Config) effectiveSlotCap() resource.Quantity {
	if c.SlotMemoryCap.IsZero() {
		return *resource.NewQuantity(DefaultSlotMemoryCapBytes, resource.BinarySI)
	}
	return c.SlotMemoryCap.DeepCopy()
}

// validateMemoryBudget checks reserve + 2*slot cap against host RAM.
// A host whose size cannot be read (non-darwin) skips the comparison.
func (c Config) validateMemoryBudget() error {
	n, err := currentPhysicalMemory()
	if errors.Is(err, errPhysicalMemoryUnavailable) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("physical memory: %w", err)
	}
	return memoryBudgetError(c.ReservedMemory, c.effectiveSlotCap(), n)
}

// memoryBudgetError reports when reserved + 2*cap exceeds physical.
// physical is the host RAM in bytes. The 2 is the two VM slots.
func memoryBudgetError(reserved, cap resource.Quantity, physical uint64) error {
	if reserved.Sign() < 0 {
		return fmt.Errorf("reserved memory must not be negative")
	}
	if cap.Sign() <= 0 {
		return fmt.Errorf("slot memory cap must be positive")
	}
	if physical == 0 {
		return fmt.Errorf("physical memory is unknown")
	}
	res := reserved.Value()
	one := cap.Value()
	if res < 0 || one < 0 {
		return fmt.Errorf("memory budget overflows int64")
	}
	sum := res + 2*one
	if sum < res {
		return fmt.Errorf("memory budget overflows int64")
	}
	if uint64(sum) > physical {
		have := resource.NewQuantity(sum, resource.BinarySI)
		host := resource.NewQuantity(int64(physical), resource.BinarySI)
		return fmt.Errorf("memory budget reserved %s + 2 * slot cap %s = %s exceeds physical RAM %s",
			reserved.String(), cap.String(), have.String(), host.String())
	}
	return nil
}

func (c *Config) mergeHardwareEnv() error {
	if v := os.Getenv("DARWIN_NODE_SLOT_MEMORY_CAP"); v != "" {
		q, err := parseNonNegativeQuantity("DARWIN_NODE_SLOT_MEMORY_CAP", v)
		if err != nil {
			return err
		}
		if q.IsZero() {
			return fmt.Errorf("DARWIN_NODE_SLOT_MEMORY_CAP: must be positive")
		}
		c.SlotMemoryCap = q
	}
	if v, ok := os.LookupEnv("DARWIN_NODE_VZ_TRACE_OUT"); ok {
		c.VZTraceOut = v
	}
	return nil
}
