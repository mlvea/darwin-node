//go:build darwin && hwgate

package hwgate

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestHW_Stage0 is the only stage that runs for real. It must finish
// inside Stage0Budget and writes one JSONL line per check.
func TestHW_Stage0(t *testing.T) {
	start := time.Now()
	p, err := CollectHost()
	if err != nil {
		t.Fatal(err)
	}
	checks := EvaluatePreflight(p)
	writeChecks(t, "0", checks)
	if time.Since(start) > Stage0Budget {
		t.Fatalf("stage 0 took %s, budget %s", time.Since(start), Stage0Budget)
	}
	if err := Failed(checks); err != nil {
		t.Fatal(err)
	}
}

// TestHW_Stage0B is the unprivileged-daemon gate. It cannot run in CI.
// The four subtests and the decision rule are the contract an operator
// scores on a Mac Mini with no console user logged in.
func TestHW_Stage0B(t *testing.T) {
	hardwarePending(t, "0b", "unprivileged daemon, SEP keybag and symlink confinement: "+
		"(1) no console user: agent, supervisor, and com.apple.Virtualization.VirtualMachine UID != 0, guest cold-boots to Running and vsock Adopt < 45s, zero -25308 / errSecInteractionNotAllowed / AKSError -536870174 in log show; "+
		"(2) headless saveMachineStateTo + restoreMachineStateFrom as _darwinnode, vsock ping < 3s, cross-UID restore fails; "+
		"(3) guest egress to a LAN IP through the userspace netstack with no nehelper Local Network denials; "+
		"(4) planted relative and absolute symlinks in pod volume and workspace dirs are rejected on re-materialisation and teardown and canary files stay unchanged. "+
		"Decision: if 1 and 2 pass, option (b) is final; if 2 fails with AKSError -536870174 only when the console is logged out, record the trace and evaluate GUI-bootstrapped supervisors as a fallback")
}

func TestHW_Stage1(t *testing.T) {
	hardwarePending(t, "1", fmt.Sprintf("%d sequential cold boots, clonefile p50<=%s p95<=%s max<=%s, Start->Running p95<=%s, Adopt+Ready p50<=%s p95<=%s hard %s, stop p95<=%s max<=%s",
		Stage1ColdBoots, Stage1ClonefileP50, Stage1ClonefileP95, Stage1ClonefileMax, Stage1StartRunningP95, Stage1ColdBootP50, Stage1ColdBootP95, Stage1ColdBootHard, Stage1StopP95, Stage1StopMax))
}

func TestHW_ClonefileUnderDualSlotIO(t *testing.T) {
	hardwarePending(t, "1", "clonefile latency while both slots have guest I/O")
}

func TestHW_Stage2(t *testing.T) {
	hardwarePending(t, "2", fmt.Sprintf("%d real-VZ lifecycles, race warnings %d, ObjC aborts %d, drain <=%s, third Start is VZErrorVirtualMachineLimitExceeded",
		Stage2Lifecycles, Stage2RaceWarnings, Stage2ObjCAborts, Stage2Drain))
}

func TestHW_VZContractWithRaceDetector(t *testing.T) {
	hardwarePending(t, "2", "vzcontract suite on real VZ with -race")
}

func TestHW_Stage3(t *testing.T) {
	hardwarePending(t, "3", fmt.Sprintf("%d pods (%d concurrent + %d sequential), distinct IOPlatformUUID, aux.img mutation, 0 entropy collisions, bad reseed <=%s, %d byte frame, %d vsock floods, ephemeral keychain",
		Stage3Pods, Stage3Concurrent, Stage3Sequential, Stage3BadReseed, Stage3OversizeFrame, Stage3VsockFlood))
}

func TestHW_VirtioFSReadOnlyAndSymlinkEscape(t *testing.T) {
	hardwarePending(t, "3", "read-only virtio-fs writes and symlink escapes return EROFS or EACCES")
}

func TestHW_Stage4A(t *testing.T) {
	hardwarePending(t, "4a", fmt.Sprintf("%s chaos, %d Never pods, %d adopt fd passes, %d node kills re-adopt <=%s, %d supervisor kills p95<=%s max<=%s, wedged reclaim <=%s",
		Stage4ADuration, Stage4APods, Stage4AAdoptPasses, Stage4ANodeKills, Stage4AReadopt, Stage4ASupervisorKills, Stage4ASupervisorDetectP95, Stage4ASupervisorDetectMax, Stage4AWedgedReclaim))
}

func TestHW_VsockHalfCloseAndGCRetention(t *testing.T) {
	hardwarePending(t, "4a", "SHUT_WR and guest-agent kill errno, plus GC retaining vsock fds")
}

func TestHW_NodeRestartVsHostRebootReconciliation(t *testing.T) {
	hardwarePending(t, "4a", "kill -9 darwin-node re-adopt versus a host reboot reconciliation")
}

func TestHW_DualSlotMemoryPressureUnderRace(t *testing.T) {
	hardwarePending(t, "4a", fmt.Sprintf("2 VMs at %d bytes each under -race", Stage4BMemoryPerVM))
}

func TestHW_Stage4B(t *testing.T) {
	hardwarePending(t, "4b", fmt.Sprintf("%s soak, >=%d pods, cooldown %s, RSS drift <=%d, unreclaimed APFS <=%d, mach ports baseline+%d",
		Stage4BDuration, Stage4BMinPods, Stage4BCooldown, Stage4BRSSDrift, Stage4BUnreclaimedAPFS, Stage4BMachPortSlack))
}

func hardwarePending(t *testing.T, stage, what string) {
	t.Helper()
	msg := "hardware-pending: stage " + stage + " " + what
	writeChecks(t, stage, []Check{{Name: "pending", OK: false, Detail: msg}})
	if os.Getenv("DARWIN_NODE_HW_GATE_EXECUTE") == "1" {
		t.Fatalf("%s; refusing to pass", msg)
	}
	t.Skip(msg)
}

func writeChecks(t *testing.T, stage string, checks []Check) {
	t.Helper()
	path := os.Getenv("DARWIN_NODE_HW_GATE_TRACE")
	if path == "" {
		return
	}
	for _, c := range checks {
		if err := AppendRecord(path, TraceRecord{
			Stage:  stage,
			Check:  c.Name,
			OK:     c.OK,
			Detail: c.Detail,
		}); err != nil {
			t.Errorf("trace %s: %v", path, err)
		}
	}
}
