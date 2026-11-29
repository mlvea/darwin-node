//go:build darwin && hwgate

package hwgate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// CollectHost samples the Mac this process is running on. Missing
// commands fail the check they feed; they do not panic.
func CollectHost() (Preflight, error) {
	root := repoRoot()
	node, supervisor := binaryPaths(root)
	nodeText, nodeErr := codesignEntitlements(node)
	supText, supErr := codesignEntitlements(supervisor)
	if nodeErr != nil {
		nodeText = nodeErr.Error()
	}
	if supErr != nil {
		supText = supErr.Error()
	}
	nofile, err := nofileLimit()
	if err != nil {
		return Preflight{}, err
	}
	home, _ := os.UserHomeDir()
	run := os.Getenv("DARWIN_NODE_RUN")
	paths := PlannedSocketPaths(home, os.TempDir(), run)
	diskutil, _ := commandOutput("diskutil", "info", "/")
	df, _ := commandOutput("df", "-k", "/")
	free, apfsErr := ParseAPFSFree(diskutil, df)
	apfs := apfsErr == nil
	if apfsErr != nil {
		free = 0
	}
	pm, _ := commandOutput("pmset", "-g")
	sleep, sleepErr := ParsePMSetSleep(pm)
	ps, _ := commandOutput("ps", "-axo", "command=")
	jobs, _ := commandOutput("launchctl", "list")
	helpers := CountLinesContaining(ps, VZHelperProcess)
	slotJobs := CountLinesContaining(jobs, SlotJobPrefix)
	freeSlots := VMSlots - slotJobs
	if freeSlots < 0 {
		freeSlots = 0
	}
	return Preflight{
		Entitlements: []EntitlementDump{
			{Name: "darwin-node", Text: nodeText},
			{Name: "darwin-vm-supervisor", Text: supText},
		},
		NOFILE:          nofile,
		SocketPaths:     paths,
		APFSFreeBytes:   free,
		APFS:            apfs,
		PMSetSleep:      sleep,
		PMSetKnown:      sleepErr == nil,
		OrphanVZHelpers: helpers,
		OrphanLaunchd:   slotJobs,
		SlotsFree:       freeSlots,
		SlotsMax:        VMSlots,
	}, nil
}

func repoRoot() string {
	if v := os.Getenv("DARWIN_NODE_ROOT"); v != "" {
		return v
	}
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

func binaryPaths(root string) (node, supervisor string) {
	node = os.Getenv("DARWIN_NODE_BIN")
	if node == "" {
		node = filepath.Join(root, "bin", "darwin-node")
	}
	supervisor = os.Getenv("DARWIN_NODE_SUPERVISOR_BIN")
	if supervisor == "" {
		supervisor = filepath.Join(root, "bin", "darwin-vm-supervisor")
	}
	return node, supervisor
}

func codesignEntitlements(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("empty binary path")
	}
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	out, err := commandOutput("codesign", "-d", "--entitlements", "-", path)
	if err != nil {
		return out, fmt.Errorf("codesign %s: %w", path, err)
	}
	return out, nil
}

func nofileLimit() (uint64, error) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return 0, err
	}
	return uint64(lim.Cur), nil
}

func commandOutput(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		return text, fmt.Errorf("%s: %w\n%s", name, err, strings.TrimSpace(text))
	}
	return text, nil
}
