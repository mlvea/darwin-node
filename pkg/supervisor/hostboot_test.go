package supervisor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHostBootDiffers(t *testing.T) {
	same := HostBoot{ID: "boot-a", Sec: 100, Usec: 5}
	cases := []struct {
		name string
		rec  HostBoot
		cur  HostBoot
		want bool
	}{
		{name: "legacy empty", rec: HostBoot{}, cur: same, want: false},
		{name: "same boot", rec: same, cur: same, want: false},
		{name: "boot id changed", rec: same, cur: HostBoot{ID: "boot-b", Sec: 100, Usec: 5}, want: true},
		{name: "boottime sec changed", rec: same, cur: HostBoot{ID: "boot-a", Sec: 101, Usec: 5}, want: true},
		{name: "boottime usec changed", rec: same, cur: HostBoot{ID: "boot-a", Sec: 100, Usec: 6}, want: true},
		{name: "id only", rec: HostBoot{ID: "boot-a"}, cur: HostBoot{ID: "boot-b"}, want: true},
		{name: "time only same", rec: HostBoot{Sec: 100, Usec: 5}, cur: HostBoot{ID: "other", Sec: 100, Usec: 5}, want: false},
		{name: "current unreadable", rec: same, cur: HostBoot{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rec.Differs(tc.cur); got != tc.want {
				t.Fatalf("Differs %v, want %v (rec %+v cur %+v)", got, tc.want, tc.rec, tc.cur)
			}
		})
	}
}

func TestStartedLedgerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	pod := filepath.Join(dir, "uid-1")
	in := StartedLedger{
		PodUID:   "uid-1",
		HostBoot: HostBoot{ID: "boot-a", Sec: 1700000000, Usec: 42},
	}
	if err := WriteStartedLedger(pod, in); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStartedLedger(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.PodUID != in.PodUID || got.ID != in.ID || got.Sec != in.Sec || got.Usec != in.Usec {
		t.Fatalf("ledger %+v, want %+v", got, in)
	}
	fi, err := os.Stat(filepath.Join(pod, startedLedgerFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 0600", fi.Mode().Perm())
	}
	if _, err := ReadStartedLedger(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing ledger: %v", err)
	}
}

func TestStartedLedgerWithoutBootIsLegacy(t *testing.T) {
	dir := t.TempDir()
	pod := filepath.Join(dir, "uid-old")
	if err := os.MkdirAll(pod, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pod, startedLedgerFile), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStartedLedger(pod)
	if err != nil {
		t.Fatal(err)
	}
	if got.Recorded() {
		t.Fatalf("empty ledger recorded a boot: %+v", got)
	}
	if got.Differs(HostBoot{ID: "now", Sec: 9}) {
		t.Fatal("legacy ledger differed from the current boot")
	}
}

func TestCurrentHostBoot(t *testing.T) {
	boot, err := CurrentHostBoot()
	if err != nil {
		t.Fatal(err)
	}
	if !boot.Recorded() || boot.Sec <= 0 {
		t.Fatalf("boot %+v, want kern.boottime and a recorded identity", boot)
	}
	if boot.ID == "" {
		t.Fatal("host_boot_id missing")
	}
	id, err := HostBootID()
	if err != nil {
		t.Fatal(err)
	}
	if boot.ID != id {
		t.Fatalf("ledger boot id %q, HostBootID %q", boot.ID, id)
	}
}
