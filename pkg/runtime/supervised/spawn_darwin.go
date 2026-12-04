//go:build darwin

package supervised

import (
	"fmt"
	"os"
	"os/exec"
)

func kickstart(slot int) error {
	label := supervisorLaunchdTarget(os.Getuid(), fmt.Sprintf("io.darwin-node.slot-%d", slot))
	out, err := exec.Command("launchctl", "kickstart", label).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kickstart %s: %w: %s", label, err, out)
	}
	return nil
}
