package hwgate

import (
	"strings"
	"testing"
)

func TestEvaluatePreflightPassAndFail(t *testing.T) {
	ok := Preflight{
		Entitlements: []EntitlementDump{
			{Name: "darwin-node", Text: `com.apple.security.virtualization`},
			{Name: "darwin-vm-supervisor", Text: `com.apple.security.virtualization`},
		},
		NOFILE:          MinNOFILE,
		SocketPaths:     []string{"/tmp/slot-0.sock", "/tmp/slot-1.sock"},
		APFSFreeBytes:   MinAPFSFreeBytes,
		APFS:            true,
		PMSetSleep:      0,
		PMSetKnown:      true,
		OrphanVZHelpers: 0,
		OrphanLaunchd:   0,
		SlotsFree:       VMSlots,
		SlotsMax:        VMSlots,
	}
	checks := EvaluatePreflight(ok)
	if err := Failed(checks); err != nil {
		t.Fatal(err)
	}
	if len(checks) < 7 {
		t.Fatalf("checks %d", len(checks))
	}

	bad := ok
	bad.NOFILE = MinNOFILE - 1
	bad.SocketPaths = []string{strings.Repeat("a", MaxUnixSocketPath+1)}
	bad.APFSFreeBytes = MinAPFSFreeBytes - 1
	bad.APFS = false
	bad.PMSetSleep = 1
	bad.OrphanVZHelpers = 1
	bad.OrphanLaunchd = 2
	bad.SlotsFree = 1
	bad.Entitlements[1].Text = "no entitlement"
	failed := EvaluatePreflight(bad)
	err := Failed(failed)
	if err == nil {
		t.Fatal("bad host passed")
	}
	text := err.Error()
	for _, name := range []string{"entitlement", "nofile", "socket", "apfs", "sleep", "orphan", "slots"} {
		if !strings.Contains(text, name) {
			t.Fatalf("failure missing %s: %s", name, text)
		}
	}
}

func TestParsePMSetSleep(t *testing.T) {
	const out = "Currently in use:\n disksleep            10\n sleep                0 (sleep prevented by powerd)\n displaysleep         10\n"
	n, err := ParsePMSetSleep(out)
	if err != nil || n != 0 {
		t.Fatalf("sleep %d err %v", n, err)
	}
	n, err = ParsePMSetSleep(" sleep                1\n")
	if err != nil || n != 1 {
		t.Fatalf("sleep %d err %v", n, err)
	}
	if _, err := ParsePMSetSleep("displaysleep 0\n"); err == nil {
		t.Fatal("displaysleep was accepted as sleep")
	}
}

func TestParseAPFSFree(t *testing.T) {
	const diskutil = "   File System Personality:   APFS\n   Container Free Space:      260.0 GB (279172874240 Bytes) (exactly 1 512-Byte-Units)\n"
	free, err := ParseAPFSFree(diskutil, "")
	if err != nil {
		t.Fatal(err)
	}
	if free != 279172874240 {
		t.Fatalf("free %d", free)
	}
	if free < MinAPFSFreeBytes {
		t.Fatal("fixture should clear 250 GiB")
	}
	if _, err := ParseAPFSFree("   File System Personality:   HFS+\n", ""); err == nil {
		t.Fatal("HFS+ accepted")
	}
	const df = "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3s1 900000000 1000 524288000 1% /\n"
	free, err = ParseAPFSFree("   File System Personality:   APFS\n", df)
	if err != nil {
		t.Fatal(err)
	}
	if free != 524288000*1024 {
		t.Fatalf("df free %d", free)
	}
}

func TestParseUlimitN(t *testing.T) {
	n, err := ParseUlimitN("65536\n")
	if err != nil || n != 65536 {
		t.Fatalf("%d %v", n, err)
	}
	n, err = ParseUlimitN("unlimited")
	if err != nil || n < MinNOFILE {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := ParseUlimitN("nope"); err == nil {
		t.Fatal("accepted garbage")
	}
}

func TestPlannedSocketPathsFitShortHome(t *testing.T) {
	paths := PlannedSocketPaths("/Users/a", "/tmp", "")
	if len(paths) < 3 {
		t.Fatalf("paths %v", paths)
	}
	if n := LongestPath(paths); n > MaxUnixSocketPath {
		t.Fatalf("longest %d in %v", n, paths)
	}
	long := PlannedSocketPaths("/Users/"+strings.Repeat("n", 80), "/tmp", "")
	if n := LongestPath(long); n <= MaxUnixSocketPath {
		t.Fatalf("long home still fits: %d %v", n, long)
	}
}

func TestCountLinesContaining(t *testing.T) {
	out := "launchd\nio.darwin-node.slot-0\ncom.apple.Virtualization.VirtualMachine\nio.darwin-node.slot-1\n"
	if n := CountLinesContaining(out, "io.darwin-node.slot-"); n != 2 {
		t.Fatalf("jobs %d", n)
	}
	if n := CountLinesContaining(out, "com.apple.Virtualization.VirtualMachine"); n != 1 {
		t.Fatalf("helpers %d", n)
	}
	if n := CountLinesContaining(out, "absent"); n != 0 {
		t.Fatalf("absent %d", n)
	}
}
