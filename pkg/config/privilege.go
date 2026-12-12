package config

import "fmt"

// RefuseRoot stops a root start unless allowRoot is set.
//
// The agent and its supervisors share one uid so Virtualization.framework
// state (.vzvmsave) stays in that user's keybag. A root process writes
// state the _darwinnode account cannot open. allowRoot is the
// --allow-root break-glass switch and defaults off.
func RefuseRoot(euid int, allowRoot bool) error {
	if euid != 0 || allowRoot {
		return nil
	}
	return fmt.Errorf("refusing to start as root (euid 0): the agent and its supervisors must run as _darwinnode so Virtualization.framework state stays in one keybag; pass --allow-root only as break-glass")
}
