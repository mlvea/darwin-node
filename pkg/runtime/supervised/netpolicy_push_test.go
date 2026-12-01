package supervised

import (
	"testing"

	"github.com/mlvea/darwin-node/pkg/netpolicy"
)

func TestRaiseNetPolicy(t *testing.T) {
	base := policySnap(1)
	if got := raiseNetPolicy(base, false, 5, "other"); got.Generation != 1 {
		t.Fatalf("unknown floor changed generation to %d", got.Generation)
	}
	if got := raiseNetPolicy(base, true, 0, ""); got.Generation != 1 {
		t.Fatalf("zero floor changed generation to %d", got.Generation)
	}
	same := raiseNetPolicy(base, true, 5, base.Hash)
	if same.Generation != 5 || same.Hash != base.Hash {
		t.Fatalf("same hash gen %d hash %s", same.Generation, same.Hash)
	}
	other := base
	other.Egress.Mode = netpolicy.EgressDeny
	other.SumHash()
	bumped := raiseNetPolicy(other, true, 5, base.Hash)
	if bumped.Generation != 6 || bumped.Hash != other.Hash {
		t.Fatalf("different hash gen %d", bumped.Generation)
	}
	high := other
	high.Generation = 9
	if got := raiseNetPolicy(high, true, 5, base.Hash); got.Generation != 9 {
		t.Fatalf("already above the floor: %d", got.Generation)
	}
}
