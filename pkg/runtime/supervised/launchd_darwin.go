//go:build darwin

package supervised

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func bootoutStaleSlots() {
	for slot := 0; slot <= 1; slot++ {
		label := fmt.Sprintf("io.darwin-node.slot-%d", slot)
		// A previous install may still have the slot in the GUI domain.
		_ = launchctl("bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label))
		_ = launchctl("bootout", supervisorLaunchdTarget(os.Getuid(), label))
		_ = launchctl("bootout", "system/"+label)
	}
}

func bootstrapSlot(slot int, plistPath string) error {
	if plistPath == "" {
		return fmt.Errorf("supervisor slot %d plist is empty", slot)
	}
	return launchctl("bootstrap", supervisorLaunchdDomain(os.Getuid()), plistPath)
}

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return nil
}
