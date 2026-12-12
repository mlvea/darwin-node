package supervised

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlvea/darwin-node/internal/safepath"
)

// supervisorLaunchdDomain is the launchd domain a transient slot job is
// bootstrapped into. It is the same uid as the agent. A GUI-session
// domain (gui/<uid>) is not used: Local Network Privacy prompts for
// LaunchAgents, and FileVault auto-login makes that session fragile.
// VZ .vzvmsave state is hardware-encrypted per user, so the supervisor
// has to be this uid. Bootout still clears a leftover gui job.
func supervisorLaunchdDomain(uid int) string {
	return fmt.Sprintf("user/%d", uid)
}

// supervisorLaunchdTarget is domain/label for kickstart and bootout.
func supervisorLaunchdTarget(uid int, label string) string {
	return supervisorLaunchdDomain(uid) + "/" + label
}

// TransientJobDir is where per-VM supervisor launchd plists are written.
// /var/run is wiped on reboot, so launchd cannot reload the job and
// respawn a supervisor that no longer has a VM. The node agent's own
// plist is not written here.
func TransientJobDir() string { return "/var/run/darwin-node" }

// SlotJob is one transient per-VM supervisor launchd job.
type SlotJob struct {
	Slot   int
	Args   []string
	Stdout string
	Stderr string
}

// WriteTransientSlotPlist writes a job with KeepAlive false and no
// RunAtLoad. The file is mode 0600. Slot is 0 or 1.
func WriteTransientSlotPlist(dir string, job SlotJob) (string, error) {
	if job.Slot < 0 || job.Slot > 1 {
		return "", fmt.Errorf("supervisor slot %d", job.Slot)
	}
	if dir == "" {
		return "", fmt.Errorf("transient job dir is empty")
	}
	if err := safepath.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	label := fmt.Sprintf("io.darwin-node.slot-%d", job.Slot)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>")
	b.WriteString(xmlEscape(label))
	b.WriteString("</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range job.Args {
		b.WriteString("\t\t<string>")
		b.WriteString(xmlEscape(arg))
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n")
	// KeepAlive false: launchd must not restart a supervisor that exited,
	// including after a host reboot if this file were still loaded.
	// RunAtLoad is omitted so boot does not start a VM-less process.
	b.WriteString("\t<key>KeepAlive</key>\n\t<false/>\n")
	if job.Stdout != "" {
		b.WriteString("\t<key>StandardOutPath</key>\n\t<string>")
		b.WriteString(xmlEscape(job.Stdout))
		b.WriteString("</string>\n")
	}
	if job.Stderr != "" {
		b.WriteString("\t<key>StandardErrorPath</key>\n\t<string>")
		b.WriteString(xmlEscape(job.Stderr))
		b.WriteString("</string>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	path := filepath.Join(dir, label+".plist")
	tmp := path + ".tmp"
	if err := safepath.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return path, nil
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// installTransientSlot writes the slot's plist under /var/run and
// submits it. KeepAlive is false and RunAtLoad is absent, so a reboot
// does not bring the supervisor back. The node-agent job is untouched.
func (r *Runtime) installTransientSlot(slot int) error {
	if r == nil {
		return fmt.Errorf("supervised runtime is nil")
	}
	args := append([]string{r.binary()}, r.supervisorArgs(slot)...)
	path, err := WriteTransientSlotPlist(TransientJobDir(), SlotJob{
		Slot:   slot,
		Args:   args,
		Stdout: fmt.Sprintf("/var/log/darwin-node/slot-%d.stdout.log", slot),
		Stderr: fmt.Sprintf("/var/log/darwin-node/slot-%d.stderr.log", slot),
	})
	if err != nil {
		return err
	}
	target := supervisorLaunchdTarget(os.Getuid(), fmt.Sprintf("io.darwin-node.slot-%d", slot))
	if err := bootstrapSlot(slot, path); err != nil && kickstart(slot) != nil {
		return fmt.Errorf("bootstrap %s: %w", target, err)
	}
	return kickstart(slot)
}

func isPerVMSlotPlist(path string) bool {
	switch filepath.Base(path) {
	case "io.darwin-node.slot-0.plist", "io.darwin-node.slot-1.plist":
		return true
	default:
		return false
	}
}

// defaultStaleSlotJobPaths are the persistent locations an older install
// may have used. The node-agent plist is not in this list.
func defaultStaleSlotJobPaths() []string {
	names := []string{"io.darwin-node.slot-0.plist", "io.darwin-node.slot-1.plist"}
	roots := []string{"/Library/LaunchAgents", "/Library/LaunchDaemons"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append([]string{filepath.Join(home, "Library", "LaunchAgents")}, roots...)
	}
	out := make([]string, 0, len(roots)*len(names))
	for _, root := range roots {
		for _, name := range names {
			out = append(out, filepath.Join(root, name))
		}
	}
	return out
}

// SweepStaleSlotJobs removes persistent per-VM supervisor plists and
// bootouts those labels. A nil paths uses the default LaunchAgents and
// LaunchDaemons locations. The node-agent plist is ignored. A missing
// file is not an error.
func SweepStaleSlotJobs(paths []string) error {
	if paths == nil {
		paths = defaultStaleSlotJobPaths()
	}
	var first error
	for _, path := range paths {
		if !isPerVMSlotPlist(path) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	bootoutStaleSlots()
	return first
}
