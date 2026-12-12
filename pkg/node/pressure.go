package node

import (
	"fmt"

	"github.com/mlvea/darwin-node/pkg/config"

	corev1 "k8s.io/api/core/v1"
)

const (
	// Userspace values of kern.memorystatus_vm_pressure_level.
	// XNU maps its internal levels onto these before the sysctl returns:
	// normal is 1, warning (and urgent) is 2, critical is 4.
	vmPressureNormal   = 1
	vmPressureWarn     = 2
	vmPressureCritical = 4

	// ReasonVMPressureLevel is MemoryPressure when the sysctl is not normal.
	ReasonVMPressureLevel = "VMPressureLevel"
	// ReasonImageCacheWatermark is DiskPressure when the image-cache
	// filesystem is at or above the image GC high threshold.
	ReasonImageCacheWatermark = "ImageCacheWatermark"
)

// memoryStatusPressured reports whether a sysctl level should set
// MemoryPressure. Zero and normal do not. Warning, critical, and any
// other non-zero level do.
func memoryStatusPressured(level int) bool {
	// 0 is unread. 1 is NOTE_MEMORYSTATUS_PRESSURE_NORMAL.
	// 2 (warning) and 4 (critical) are pressure, and so is any other value.
	return level != 0 && level != vmPressureNormal
}

func imageGCHigh(inv Inventory) int {
	if inv.Cfg.ImageGCHigh <= 0 {
		return config.DefaultImageGCHigh
	}
	return inv.Cfg.ImageGCHigh
}

func cacheWatermarkReached(used float64, high int) bool {
	if high <= 0 {
		high = config.DefaultImageGCHigh
	}
	return used >= float64(high)/100
}

// hostPressure is MemoryPressure and DiskPressure. A failed host probe
// wins, matching the historical Unknown conditions. Otherwise a used
// fraction above 90% reports pressure, and so does the darwin memory
// level or the image-cache GC watermark when those reads succeeded.
func hostPressure(inv Inventory) (memSt corev1.ConditionStatus, memReason, memMsg string, diskSt corev1.ConditionStatus, diskReason, diskMsg string) {
	memSt = corev1.ConditionFalse
	memReason, memMsg = "HasSufficientMemory", "host memory above reservation"
	diskSt = corev1.ConditionFalse
	diskReason, diskMsg = "HasNoDiskPressure", "host disk above reservation"
	if inv.ProbeFailed != "" {
		return corev1.ConditionUnknown, "ProbeFailed", inv.ProbeFailed,
			corev1.ConditionUnknown, "ProbeFailed", inv.ProbeFailed
	}
	if inv.Host.MemoryUsedFrac > 0.90 {
		memSt = corev1.ConditionTrue
		memReason, memMsg = "MemoryPressure", "host memory used > 90%"
	}
	if inv.Host.DiskUsedFrac > 0.90 {
		diskSt = corev1.ConditionTrue
		diskReason, diskMsg = "DiskPressure", "host disk used > 90%"
	}
	if inv.MemLevelSet && memoryStatusPressured(inv.MemLevel) {
		memSt = corev1.ConditionTrue
		memReason = ReasonVMPressureLevel
		memMsg = fmt.Sprintf("kern.memorystatus_vm_pressure_level=%d", inv.MemLevel)
	}
	if inv.CacheUsedSet && cacheWatermarkReached(inv.CacheUsed, imageGCHigh(inv)) {
		high := imageGCHigh(inv)
		diskSt = corev1.ConditionTrue
		diskReason = ReasonImageCacheWatermark
		diskMsg = fmt.Sprintf("image cache filesystem is %.1f%% used; image GC watermark is %d%%", inv.CacheUsed*100, high)
	}
	return
}
