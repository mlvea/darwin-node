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
	if !strings.Contains(args, "--vm-network=userspace") || !strings.Contains(args, "--vm-net-mtu=1500") || !strings.Contains(args, "--slot=1") {
		t.Fatalf("args %s", args)
	}
	r.NetMTU = 9000
	jumbo := strings.Join(r.supervisorArgs(1), " ")
	if !strings.Contains(jumbo, "--vm-net-mtu=9000") {
		t.Fatalf("args %s", jumbo)
	}
	r.UserspaceNetwork = false
	plain := strings.Join(r.supervisorArgs(1), " ")
	if !strings.Contains(plain, "--vm-network=nat") || strings.Contains(plain, "userspace") || strings.Contains(plain, "vm-net-mtu") {
		t.Fatalf("nat args %s", plain)
	}
}
