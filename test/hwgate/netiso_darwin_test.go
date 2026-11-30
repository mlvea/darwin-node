//go:build darwin && hwgate

package hwgate

import (
	"os"
	"runtime"
	"testing"
)

// TestHW_MultiTenantNetworkIsolation scores the guest probe JSON.
// It skips when this Mac is not arm64, when the userspace gateway is
// off, or when no result file has been assembled. CI does not boot a VM.
func TestHW_MultiTenantNetworkIsolation(t *testing.T) {
	action, msg := DecideIsolation(
		runtime.GOOS,
		runtime.GOARCH,
		UserspaceGatewayEnabled(os.Getenv(EnvUserspaceGateway)),
		os.Getenv(EnvNetResult),
		os.Getenv(EnvExecute) == "1",
	)
	switch action {
	case GateSkip:
		writeChecks(t, "3", []Check{{Name: "net-isolation", OK: false, Detail: msg}})
		t.Skip(msg)
	case GateRefuse:
		writeChecks(t, "3", []Check{{Name: "net-isolation", OK: false, Detail: msg}})
		t.Fatal(msg)
	}
	path := os.Getenv(EnvNetResult)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	got, err := ParseIsolationResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	checks := EvaluateIsolation(got)
	writeChecks(t, "3", checks)
	if err := Failed(checks); err != nil {
		t.Fatal(err)
	}
}
