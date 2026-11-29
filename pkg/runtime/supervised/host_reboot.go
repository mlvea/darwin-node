package supervised

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlvea/darwin-node/pkg/supervisor"
)

// skipDialForHostReboot is true when every pod under StateDir has a
// started ledger from a different host boot. Legacy entries, and a
// ledger that matches this boot, keep today's Recover dial.
func (r *Runtime) skipDialForHostReboot(ctx context.Context) bool {
	if r == nil || r.StateDir == "" {
		return false
	}
	cur, err := supervisor.CurrentHostBoot()
	if err != nil || !cur.Recorded() {
		return false
	}
	ents, err := os.ReadDir(r.StateDir)
	if err != nil {
		return false
	}
	var changed, same, unknown int
	for _, ent := range ents {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "darwin-warm-") {
			continue
		}
		led, err := supervisor.ReadStartedLedger(filepath.Join(r.StateDir, name))
		if err != nil || !led.Recorded() || (led.PodUID != "" && led.PodUID != name) {
			unknown++
			continue
		}
		if led.Differs(cur) || supervisor.PodRebooted(ctx, name) {
			changed++
			continue
		}
		same++
	}
	return changed > 0 && same == 0 && unknown == 0
}

// slotRebooted reports that this slot's lease belongs to a previous
// host boot. The check reads the lease file only. It does not dial.
func (r *Runtime) slotRebooted(ctx context.Context, slot int) bool {
	if r == nil {
		return false
	}
	lease, err := supervisor.ReadLease(r.RunDir, slot)
	if err != nil {
		return false
	}
	if supervisor.PodRebooted(ctx, lease.PodUID) {
		return true
	}
	if lease.HostBootID != "" {
		if cur, err := supervisor.HostBootID(); err == nil && cur != "" && cur != lease.HostBootID {
			return true
		}
	}
	if r.StateDir == "" || lease.PodUID == "" {
		return false
	}
	led, err := supervisor.ReadStartedLedger(filepath.Join(r.StateDir, lease.PodUID))
	if err != nil || !led.Recorded() {
		return false
	}
	cur, err := supervisor.CurrentHostBoot()
	if err != nil || !cur.Recorded() {
		return false
	}
	return led.Differs(cur)
}
