package supervisor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/mlvea/darwin-node/internal/safepath"
)

// HostBoot is the host generation recorded when a workload starts.
// Sec and Usec are kern.boottime (Darwin timeval, or Linux btime with
// a zero microsecond). ID is the existing host_boot_id when the kernel
// has one. It is not the VM boot UUID stored in a lease as boot_id.
type HostBoot struct {
	ID   string `json:"host_boot_id,omitempty"`
	Sec  int64  `json:"kern_boottime_sec,omitempty"`
	Usec int32  `json:"kern_boottime_usec,omitempty"`
}

// Recorded reports whether this value can be compared to a later boot.
// A zero value is a legacy ledger entry and keeps today's recovery.
func (b HostBoot) Recorded() bool {
	return b.Sec != 0 || b.ID != ""
}

// Differs reports that rec was written on a different host boot than cur.
// An empty recorded identity does not differ. A current identity that
// was not read does not differ either, so the caller keeps today's path
// instead of failing a pod it cannot prove was interrupted by a reboot.
func (b HostBoot) Differs(cur HostBoot) bool {
	if !b.Recorded() || !cur.Recorded() {
		return false
	}
	if b.Sec != 0 && (b.Sec != cur.Sec || b.Usec != cur.Usec) {
		return true
	}
	if b.ID != "" && cur.ID != "" && b.ID != cur.ID {
		return true
	}
	return false
}

// loadHostBoot is CurrentHostBoot. Tests replace it.
var loadHostBoot atomic.Value

func init() {
	loadHostBoot.Store(readHostBoot)
}

// CurrentHostBoot reads kern.boottime and, when the kernel provides it,
// the same host_boot_id AnnotateProcess stores in a lease.
func CurrentHostBoot() (HostBoot, error) {
	fn := loadHostBoot.Load().(func() (HostBoot, error))
	return fn()
}

// TestingSetHostBoot replaces CurrentHostBoot until the returned
// function runs. A nil fn restores the kernel read.
func TestingSetHostBoot(fn func() (HostBoot, error)) func() {
	prev := loadHostBoot.Load().(func() (HostBoot, error))
	if fn == nil {
		fn = readHostBoot
	}
	loadHostBoot.Store(fn)
	return func() { loadHostBoot.Store(prev) }
}

func readHostBoot() (HostBoot, error) {
	var b HostBoot
	sec, usec, timeErr := hostBootTime()
	if timeErr == nil {
		b.Sec = sec
		b.Usec = usec
	}
	if id, err := HostBootID(); err == nil {
		b.ID = id
	}
	if b.Recorded() {
		return b, nil
	}
	if timeErr != nil {
		return HostBoot{}, timeErr
	}
	return HostBoot{}, fmt.Errorf("host boot identity is empty")
}

// startedLedgerFile is <pod dir>/started. The pod directory lives under
// the cache, which survives a reboot. The run directory does not.
const startedLedgerFile = "started"

// StartedLedger is the persistent record of the host boot a pod's
// workload was started on.
type StartedLedger struct {
	PodUID string `json:"pod_uid,omitempty"`
	HostBoot
}

// WriteStartedLedger atomically replaces <podDir>/started. The file is
// mode 0600. The directory is created mode 0700.
func WriteStartedLedger(podDir string, led StartedLedger) error {
	if podDir == "" {
		return fmt.Errorf("pod dir is empty")
	}
	if err := safepath.MkdirAll(podDir, 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(led, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	final := filepath.Join(podDir, startedLedgerFile)
	// A unique temp name: two Running events for different pods, or a
	// sidecar restart overlapping the first write, must not share
	// started.tmp. A delete can remove the directory between create and
	// rename; that returns the filesystem error.
	f, err := os.CreateTemp(podDir, ".started-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, final)
}

// ReadStartedLedger loads <podDir>/started. A missing file is os.ErrNotExist.
// A document with no boot identity is a legacy entry: Recorded is false
// and Differs is false.
func ReadStartedLedger(podDir string) (StartedLedger, error) {
	body, err := os.ReadFile(filepath.Join(podDir, startedLedgerFile))
	if err != nil {
		return StartedLedger{}, err
	}
	var led StartedLedger
	if err := json.Unmarshal(body, &led); err != nil {
		return StartedLedger{}, err
	}
	return led, nil
}
