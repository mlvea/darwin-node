package supervised

import (
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/types"
)

func TestSupervisorArgsUserspaceFlag(t *testing.T) {
	r := &Runtime{Options: Options{
		RunDir:           "/tmp/darwin-node",
		Deadman:          time.Minute,
		VMRuntime:        types.RuntimeVZ,
		UserspaceNetwork: true,
	}}
	args := strings.Join(r.supervisorArgs(1), " ")
	if !strings.Contains(args, "--vm-network=userspace") || !strings.Contains(args, "--slot=1") {
		t.Fatalf("args %s", args)
	}
	r.UserspaceNetwork = false
	plain := strings.Join(r.supervisorArgs(1), " ")
	if strings.Contains(plain, "vm-network") {
		t.Fatalf("default args include a network flag: %s", plain)
	}
}
