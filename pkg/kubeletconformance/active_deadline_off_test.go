package kubeletconformance

import (
	"os"
	"testing"

	"github.com/mlvea/darwin-node/pkg/config"
)

// TestMain turns the node deadline ceiling off for this suite. Several
// cases advance a virtual clock by a one-hour probe period, which is
// longer than the 90 minute default. That advance means "the probe is
// due", not "the pod has been wedged for 90 minutes". Deadline behaviour
// is covered in pkg/engine.
func TestMain(m *testing.M) {
	config.SetMaxActiveDeadline(0)
	os.Exit(m.Run())
}
