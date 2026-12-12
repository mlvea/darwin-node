package node

import (
	"strconv"
	"strings"

	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// LabelOS is the macOS scheduling label. The taint key is the same
	// string; kubernetes.io/os stays darwin.
	LabelOS = "darwin.node/os"
	// LabelHostMacOSMajor is the host product-version major, for example "26".
	LabelHostMacOSMajor = "darwin.node/host-macos-major"
	// LabelCPUModel is the normalized machdep.cpu.brand_string.
	// feature.node.kubernetes.io/cpu-model.name stays as it was.
	LabelCPUModel = "darwin.node/cpu-model"
	// LabelSlotCapacity is the number of macOS VM slots this node advertises.
	LabelSlotCapacity = "darwin.node/slot-capacity"
	// LabelSlotMemoryGiB is the per-slot guest RAM cap in binary GiB.
	LabelSlotMemoryGiB = "darwin.node/slot-memory-gib"
)

// NormalizeCPUModel turns a machdep.cpu.brand_string into a label value.
// "Apple M4 Pro" becomes "apple-m4-pro".
func NormalizeCPUModel(brand string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(strings.TrimSpace(brand)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			hyphen = false
		default:
			if b.Len() > 0 && !hyphen {
				b.WriteByte('-')
				hyphen = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	return out
}

// MacOSMajor returns the leading integer of a product version.
// "26.0.1" and "macOS 26.0" are both "26".
func MacOSMajor(productVersion string) string {
	s := strings.TrimSpace(productVersion)
	i := 0
	for i < len(s) && (s[i] < '0' || s[i] > '9') {
		i++
	}
	j := i
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if i == j {
		return ""
	}
	return s[i:j]
}

func applyShapeLabels(n *corev1.Node, inv Inventory) {
	if n == nil {
		return
	}
	if n.Labels == nil {
		n.Labels = map[string]string{}
	}
	n.Labels[LabelOS] = "macos"
	n.Labels[LabelSlotCapacity] = strconv.Itoa(slotCapacity(inv))
	if gib := slotMemoryGiB(SlotMemoryCap(inv.Cfg)); gib != "" {
		n.Labels[LabelSlotMemoryGiB] = gib
	}
	brand := inv.ShapeBrand
	if brand == "" {
		brand = inv.Host.CPUModel
	}
	if model := NormalizeCPUModel(brand); model != "" {
		n.Labels[LabelCPUModel] = model
	}
	if major := MacOSMajor(inv.ShapeProductVersion); major != "" {
		n.Labels[LabelHostMacOSMajor] = major
	}
}

func slotCapacity(inv Inventory) int {
	if inv.Slots != nil {
		return inv.Slots.Max()
	}
	if inv.Cfg.MaxVMs > 0 {
		return inv.Cfg.MaxVMs
	}
	return types.AppleMaxConcurrentVMs
}

func slotMemoryGiB(q resource.Quantity) string {
	const gib = int64(1 << 30)
	b := q.Value()
	if b <= 0 {
		return ""
	}
	if b%gib == 0 {
		return strconv.FormatInt(b/gib, 10)
	}
	tenths := (b*10 + gib/2) / gib
	whole := tenths / 10
	frac := tenths % 10
	if frac == 0 {
		return strconv.FormatInt(whole, 10)
	}
	return strconv.FormatInt(whole, 10) + "." + strconv.FormatInt(frac, 10)
}
