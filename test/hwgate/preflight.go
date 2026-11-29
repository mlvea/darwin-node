package hwgate

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// EntitlementDump is one codesign -d --entitlements dump.
type EntitlementDump struct {
	Name string
	Text string
}

// Preflight is the host snapshot Stage 0 scores. Parsers fill it from
// command output so the decision can be tested without a Mac.
type Preflight struct {
	Entitlements    []EntitlementDump
	NOFILE          uint64
	SocketPaths     []string
	APFSFreeBytes   uint64
	APFS            bool
	PMSetSleep      int
	PMSetKnown      bool
	OrphanVZHelpers int
	OrphanLaunchd   int
	SlotsFree       int
	SlotsMax        int
}

// Check is one Stage 0 result. Name is the word Failed includes.
type Check struct {
	Name   string
	OK     bool
	Detail string
}

// EvaluatePreflight scores every check. It does not stop at the first
// failure; Failed reports the set.
func EvaluatePreflight(p Preflight) []Check {
	return []Check{
		entitlementCheck(p.Entitlements),
		nofileCheck(p.NOFILE),
		socketCheck(p.SocketPaths),
		apfsCheck(p.APFS, p.APFSFreeBytes),
		sleepCheck(p.PMSetKnown, p.PMSetSleep),
		orphanCheck(p.OrphanVZHelpers, p.OrphanLaunchd),
		slotsCheck(p.SlotsFree, p.SlotsMax),
	}
}

// Failed returns nil when every check passed. The error names each
// failed check so a log line can be grepped.
func Failed(checks []Check) error {
	var b strings.Builder
	for _, c := range checks {
		if c.OK {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("; ")
		}
		b.WriteString(c.Name)
		if c.Detail != "" {
			b.WriteString(": ")
			b.WriteString(c.Detail)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return errors.New(b.String())
}

func entitlementCheck(dumps []EntitlementDump) Check {
	have := map[string]bool{}
	for _, d := range dumps {
		if strings.Contains(d.Text, RequiredEntitlement) {
			have[d.Name] = true
		}
	}
	ok := have["darwin-node"] && have["darwin-vm-supervisor"]
	detail := RequiredEntitlement
	if !ok {
		detail = fmt.Sprintf("darwin-node and darwin-vm-supervisor must both show %s", RequiredEntitlement)
	}
	return Check{Name: "entitlement", OK: ok, Detail: detail}
}

func nofileCheck(n uint64) Check {
	return Check{
		Name:   "nofile",
		OK:     n >= MinNOFILE,
		Detail: fmt.Sprintf("ulimit -n %d, need >= %d", n, MinNOFILE),
	}
}

func socketCheck(paths []string) Check {
	n := LongestPath(paths)
	ok := len(paths) > 0 && n <= MaxUnixSocketPath
	return Check{
		Name:   "socket",
		OK:     ok,
		Detail: fmt.Sprintf("longest unix socket path %d bytes, max %d", n, MaxUnixSocketPath),
	}
}

func apfsCheck(apfs bool, free uint64) Check {
	ok := apfs && free >= MinAPFSFreeBytes
	return Check{
		Name:   "apfs",
		OK:     ok,
		Detail: fmt.Sprintf("apfs=%t free %d bytes, need >= %d", apfs, free, MinAPFSFreeBytes),
	}
}

func sleepCheck(known bool, sleep int) Check {
	return Check{
		Name:   "sleep",
		OK:     known && sleep == 0,
		Detail: fmt.Sprintf("pmset sleep %d known=%t, need 0", sleep, known),
	}
}

func orphanCheck(helpers, jobs int) Check {
	return Check{
		Name:   "orphan",
		OK:     helpers == 0 && jobs == 0,
		Detail: fmt.Sprintf("orphan vz helpers %d launchd jobs %d, need 0", helpers, jobs),
	}
}

func slotsCheck(free, max int) Check {
	return Check{
		Name:   "slots",
		OK:     max == VMSlots && free == VMSlots,
		Detail: fmt.Sprintf("slots free %d/%d, need %d/%d", free, max, VMSlots, VMSlots),
	}
}

// ParsePMSetSleep reads `pmset -g`. The first field must be exactly
// "sleep"; disksleep and displaysleep are different settings.
func ParsePMSetSleep(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "sleep" {
			continue
		}
		n, err := strconv.Atoi(fields[1])
		if err != nil {
			return 0, fmt.Errorf("pmset sleep %q: %w", fields[1], err)
		}
		return n, nil
	}
	return 0, errors.New("pmset: no sleep setting")
}

// ParseAPFSFree reads `diskutil info` and, when the volume is APFS but
// the container byte count is missing, `df -k` available blocks.
func ParseAPFSFree(diskutil, df string) (uint64, error) {
	apfs := false
	saw := false
	for _, line := range strings.Split(diskutil, "\n") {
		if !strings.Contains(line, "File System Personality:") {
			continue
		}
		saw = true
		if strings.Contains(line, "APFS") {
			apfs = true
		}
	}
	if !saw || !apfs {
		return 0, errors.New("diskutil: not APFS")
	}
	if n, ok := bytesInParens(diskutil); ok {
		return n, nil
	}
	return parseDFAvailable(df)
}

func bytesInParens(s string) (uint64, bool) {
	const mark = " Bytes)"
	i := strings.Index(s, mark)
	if i < 0 {
		return 0, false
	}
	j := strings.LastIndex(s[:i], "(")
	if j < 0 {
		return 0, false
	}
	raw := strings.ReplaceAll(strings.TrimSpace(s[j+1:i]), ",", "")
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseDFAvailable(df string) (uint64, error) {
	lines := strings.Split(strings.TrimSpace(df), "\n")
	if len(lines) < 2 {
		return 0, errors.New("df: no data line")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, errors.New("df: short line")
	}
	blocks, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("df available: %w", err)
	}
	return blocks * 1024, nil
}

// ParseUlimitN reads the text of `ulimit -n`. "unlimited" is MaxUint64.
func ParseUlimitN(out string) (uint64, error) {
	s := strings.TrimSpace(out)
	if s == "unlimited" {
		return math.MaxUint64, nil
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ulimit -n %q: %w", s, err)
	}
	return n, nil
}

// PlannedSocketPaths is the longest set of unix sockets the node opens
// for a home directory, a temp directory, and an optional run directory.
// An empty run directory uses the default Application Support path.
// The console name is the 8-hex-digit shape from the console listener.
func PlannedSocketPaths(home, temp, run string) []string {
	if run == "" {
		run = filepath.Join(home, "Library", "Application Support", "io.darwin-node.node", "run")
	}
	return []string{
		filepath.Join(run, "slot-0.sock"),
		filepath.Join(run, "slot-1.sock"),
		filepath.Join(temp, "darwin-console-01234567.sock"),
	}
}

// LongestPath is the longest path in bytes. An empty list is 0.
func LongestPath(paths []string) int {
	n := 0
	for _, p := range paths {
		if len(p) > n {
			n = len(p)
		}
	}
	return n
}

// CountLinesContaining counts lines that contain substr.
func CountLinesContaining(out, substr string) int {
	if substr == "" {
		return 0
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, substr) {
			n++
		}
	}
	return n
}
