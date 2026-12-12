//go:build darwin

package hostconfig

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const commandTimeout = 2 * time.Second

// NewOSProber shells out to pmset, sysctl, defaults, sw_vers, and mdutil.
// Each command has its own timeout. A failure is returned so the caller
// keeps the last good fingerprint instead of publishing a partial one.
//
// TODO(hardware-pending): codesign -d --entitlements on the running
// binary, hashed, as a drain-gated label. Omitted until that read is
// cheap and stable on a Mac Mini.
func NewOSProber() Prober { return darwinProber{} }

type darwinProber struct{}

func (darwinProber) Probe(ctx context.Context) (Probe, error) {
	inv := map[string]string{}
	var errs []error

	pm, err := runCmd(ctx, "pmset", "-g")
	if err != nil {
		errs = append(errs, fmt.Errorf("pmset: %w", err))
	} else {
		for k, v := range parsePMSet(pm) {
			inv[k] = v
		}
	}

	args := append([]string{}, probedSysctls...)
	sys, err := runCmd(ctx, "sysctl", args...)
	if err != nil {
		errs = append(errs, fmt.Errorf("sysctl: %w", err))
	} else {
		for k, v := range parseSysctl(sys) {
			inv[k] = v
		}
	}

	def, err := runCmd(ctx, "defaults", "read", "/Library/Preferences/com.apple.SoftwareUpdate")
	if err != nil {
		sched, serr := runCmd(ctx, "softwareupdate", "--schedule")
		if serr != nil {
			errs = append(errs, fmt.Errorf("softwareupdate: %w", err))
		} else {
			for k, v := range parseSoftwareUpdateSchedule(sched) {
				inv[k] = v
			}
		}
	} else {
		for k, v := range parseSoftwareUpdateDefaults(def) {
			inv[k] = v
		}
	}

	// mdutil often errors on a volume that is not indexed. unknown is a
	// reading, not a failed probe.
	if md, err := runCmd(ctx, "mdutil", "-s", "/"); err != nil {
		inv["spotlight"] = "unknown"
	} else {
		inv["spotlight"] = parseMdutil(md)
	}

	var build, version string
	if b, err := runCmd(ctx, "sysctl", "-n", "kern.osversion"); err != nil {
		errs = append(errs, fmt.Errorf("kern.osversion: %w", err))
	} else {
		build = strings.TrimSpace(b)
	}
	if v, err := runCmd(ctx, "sw_vers", "-productVersion"); err != nil {
		errs = append(errs, fmt.Errorf("sw_vers: %w", err))
	} else {
		version = parseSwVers(v)
	}
	if len(errs) > 0 {
		return Probe{}, errors.Join(errs...)
	}
	return Probe{Invariants: inv, OSBuild: build, OSVersion: version}, nil
}

func runCmd(ctx context.Context, name string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}
