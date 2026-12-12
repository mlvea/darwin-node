package hwgate

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHWGateScriptDeclaresStagesAndExits(t *testing.T) {
	path := hwGateScript(t)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, needle := range []string{
		"TestHW_Stage0",
		"TestHW_Stage0B",
		"AKSError -536870174",
		"errSecInteractionNotAllowed",
		"saveMachineStateTo",
		"option (b)",
		"TestHW_Stage1",
		"TestHW_ClonefileUnderDualSlotIO",
		"TestHW_Stage2",
		"TestHW_VZContractWithRaceDetector",
		"TestHW_Stage3",
		"TestHW_VirtioFSReadOnlyAndSymlinkEscape",
		"TestHW_MultiTenantNetworkIsolation",
		"DARWIN_NODE_USERSPACE_GATEWAY",
		"guest-net-probe.sh",
		"TestHW_Stage4A",
		"TestHW_VsockHalfCloseAndGCRetention",
		"TestHW_NodeRestartVsHostRebootReconciliation",
		"TestHW_DualSlotMemoryPressureUnderRace",
		"TestHW_Stage4B",
		"--stage",
		"--trace",
		".cache/hw-gate/trace.jsonl",
		"exit 2",
		"exit 1",
		"exit 0",
		"hwgate",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("script missing %q", needle)
		}
	}
	cmd := exec.Command("bash", "-n", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

func TestHWGateScriptRefusesNonDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		t.Skip("this host can run the gate")
	}
	cmd := exec.Command("bash", hwGateScript(t), "--stage", "0")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("non-darwin host passed:\n%s", out)
	}
	var exit int
	if ee, ok := err.(*exec.ExitError); ok {
		exit = ee.ExitCode()
	}
	if exit != 2 {
		t.Fatalf("exit %d, want 2 (hardware-pending)\n%s", exit, out)
	}
	if !strings.Contains(string(out), "hardware-pending") {
		t.Fatalf("output %s", out)
	}
}

func TestHWGateScriptStage3RefusesNonDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		t.Skip("this host can run the gate")
	}
	cmd := exec.Command("bash", hwGateScript(t), "--stage", "3")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("non-darwin stage 3 passed:\n%s", out)
	}
	var exit int
	if ee, ok := err.(*exec.ExitError); ok {
		exit = ee.ExitCode()
	}
	if exit != 2 {
		t.Fatalf("exit %d, want 2\n%s", exit, out)
	}
	if !strings.Contains(string(out), "hardware-pending") {
		t.Fatalf("output %s", out)
	}
}

func hwGateScript(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "scripts", "hw-gate.sh")
}
