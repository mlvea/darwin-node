//go:build !darwin

package supervised

import "fmt"

func bootoutStaleSlots() {}

func bootstrapSlot(slot int, plistPath string) error {
	return fmt.Errorf("launchd slot %d is only available on darwin (%s)", slot, plistPath)
}
