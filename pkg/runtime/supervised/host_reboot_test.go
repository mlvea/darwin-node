package supervised

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"
)

// TestRecoverDoesNotDialWhenHostBootChanged is a lease that survived in a
// persistent run dir after the host boot id changed. Recover must not open
// the socket: a respawned supervisor has no VM, and the dead-man is not
// this pod's wait.
func TestRecoverDoesNotDialWhenHostBootChanged(t *testing.T) {
	dir := t.TempDir()
	cur, err := supervisor.HostBootID()
	if err != nil {
		t.Fatal(err)
	}
	if err := supervisor.WriteLease(dir, 0, supervisor.Lease{
		PodUID: "uid-rebooted", PodName: "job", Namespace: "default",
		BootID: "vm-boot", HMACToken: "aa", ImageDigest: "local/macos:test",
		SupervisorPID: 1, SupervisorProcStart: 1,
		HostBootID: cur + "-previous",
	}); err != nil {
		t.Fatal(err)
	}
	dials := 0
	rt := New(Options{
		RunDir: dir,
		Slots:  1,
		Dial: func(context.Context, int) (*supervisor.Client, error) {
			dials++
			return nil, errors.New("dialed")
		},
		VMRuntime: types.RuntimeFake,
		Deadman:   5 * time.Minute,
	})
	clk := time.Now()
	got, err := rt.Recover(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("recovered %d machines after a host boot change", len(got))
	}
	if dials != 0 {
		t.Fatalf("dialed %d times after the host boot id changed", dials)
	}
	if time.Since(clk) >= time.Second {
		t.Fatalf("Recover took %s", time.Since(clk))
	}
	if rt.HeldSlots() != 0 || rt.FreeSlots() != 1 {
		t.Fatalf("slots held %d free %d", rt.HeldSlots(), rt.FreeSlots())
	}
}

// TestRecoverSkipsDialWhenStartedBootDiffers is a wiped run directory
// (no lease, no socket) and a persistent started ledger from the previous
// boot. Both slots must stay untouched.
func TestRecoverSkipsDialWhenStartedBootDiffers(t *testing.T) {
	run := t.TempDir()
	state := t.TempDir()
	for _, uid := range []string{"uid-a", "uid-b"} {
		pod := filepath.Join(state, uid)
		if err := supervisor.WriteStartedLedger(pod, supervisor.StartedLedger{
			PodUID:   uid,
			HostBoot: supervisor.HostBoot{ID: "previous-boot", Sec: 1, Usec: 1},
		}); err != nil {
			t.Fatal(err)
		}
	}
	dials := 0
	rt := New(Options{
		RunDir:   run,
		StateDir: state,
		Slots:    2,
		Deadman:  5 * time.Minute,
		Dial: func(context.Context, int) (*supervisor.Client, error) {
			dials++
			return nil, errors.New("dialed")
		},
		VMRuntime: types.RuntimeFake,
	})
	start := time.Now()
	got, err := rt.Recover(context.Background(), []supervisor.PodPresence{
		{UID: "uid-a", Found: true},
		{UID: "uid-b", Found: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) >= time.Second {
		t.Fatalf("Recover took %s, want < 1s without the dead-man", time.Since(start))
	}
	if len(got) != 0 || dials != 0 {
		t.Fatalf("recovered %d dials %d", len(got), dials)
	}
	if rt.HeldSlots() != 0 || rt.FreeSlots() != 2 {
		t.Fatalf("slots held %d free %d", rt.HeldSlots(), rt.FreeSlots())
	}
	if _, err := os.Stat(supervisor.SocketPath(run, 0)); !os.IsNotExist(err) {
		t.Fatalf("socket appeared: %v", err)
	}
}

func TestLegacyStartedLedgerStillDials(t *testing.T) {
	run := t.TempDir()
	state := t.TempDir()
	pod := filepath.Join(state, "uid-legacy")
	if err := os.MkdirAll(pod, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pod, "started"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dials := 0
	rt := New(Options{
		RunDir:   run,
		StateDir: state,
		Slots:    1,
		Dial: func(context.Context, int) (*supervisor.Client, error) {
			dials++
			return nil, errors.New("gone")
		},
		VMRuntime: types.RuntimeFake,
	})
	if _, err := rt.Recover(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if dials == 0 {
		t.Fatal("legacy ledger skipped the dial")
	}
}
