package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/runtime/supervised"
	"github.com/mlvea/darwin-node/pkg/supervisor"
	"github.com/mlvea/darwin-node/pkg/types"

	corev1 "k8s.io/api/core/v1"
)

func TestWorkloadStartRecordsHostBoot(t *testing.T) {
	leakcheck.Check(t)
	restore := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-now", Sec: 1700000100, Usec: 7}, nil
	})
	t.Cleanup(restore)
	e := testEngine(t)
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Create(context.Background(), samplePod("job", "uid-boot"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "job", corev1.PodRunning)
	led := waitStartedLedger(t, e.cfg.CacheDir, "uid-boot")
	if led.ID != "boot-now" || led.Sec != 1700000100 || led.Usec != 7 || led.PodUID != "uid-boot" {
		t.Fatalf("ledger %+v", led)
	}
}

// TestStartedLedgerWriteRacesPodDirRemoval is the macOS failure where
// Close still sees the pod directory and TempDir RemoveAll reports
// "directory not empty". Running is visible before the ledger write
// creates .started-*. A concurrent removal can unlink the earlier
// entries, then rmdir sees that new file.
func TestStartedLedgerWriteRacesPodDirRemoval(t *testing.T) {
	restoreBoot := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-race", Sec: 42, Usec: 1}, nil
	})
	t.Cleanup(restoreBoot)

	e := testEngine(t)
	t.Cleanup(func() { _ = e.Close() })

	entered := make(chan struct{})
	emptied := make(chan struct{})
	created := make(chan struct{})
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var once sync.Once
	prev := startedLedgerWrite
	startedLedgerWrite = func(dir string, led supervisor.StartedLedger) error {
		var pauseErr error
		once.Do(func() {
			pauseErr = holdStartedLedgerFile(ctx, dir, entered, emptied, created, release)
		})
		if pauseErr != nil {
			return pauseErr
		}
		return prev(dir, led)
	}
	t.Cleanup(func() { startedLedgerWrite = prev })

	if err := e.Create(context.Background(), samplePod("b", "u-ncpu-b"), Credentials{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("start goroutine did not reach the started-ledger write")
	}
	got, err := e.Get("default", "b")
	if err != nil || got.Status.Phase != corev1.PodRunning {
		phase := corev1.PodPhase("")
		if got != nil {
			phase = got.Status.Phase
		}
		t.Fatalf("phase while the ledger write is in progress: %v %s", err, phase)
	}

	podDir := filepath.Join(e.cfg.CacheDir, "pods", "u-ncpu-b")
	removePodDirEntries(t, podDir)

	closed := make(chan struct{})
	go func() {
		_ = e.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while the started-ledger write was still blocked")
	case <-time.After(300 * time.Millisecond):
	}

	close(emptied)
	select {
	case <-created:
	case <-time.After(5 * time.Second):
		t.Fatal(".started-* was not created")
	}
	ents, err := os.ReadDir(podDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	open := false
	for _, ent := range ents {
		names = append(names, ent.Name())
		if strings.HasPrefix(ent.Name(), ".started-") {
			open = true
		}
	}
	if !open {
		t.Fatalf("pod dir entries %q, want .started-*", names)
	}
	if err := os.Remove(podDir); !errors.Is(err, syscall.ENOTEMPTY) {
		t.Fatalf("rmdir while .started-* exists: %v, want directory not empty", err)
	}

	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the ledger file was closed")
	}
	if _, err := os.Stat(podDir); !os.IsNotExist(err) {
		t.Fatalf("pod dir after Close: %v", err)
	}
}

// holdStartedLedgerFile is the start goroutine's ledger write. It reports
// that Running is already published, waits until the pod directory has
// been emptied, then creates .started-* and holds the fd until release.
// Cancelling ctx unblocks a failed test so Close can join the goroutine.
func holdStartedLedgerFile(ctx context.Context, dir string, entered, emptied, created, release chan struct{}) error {
	close(entered)
	select {
	case <-emptied:
	case <-ctx.Done():
		return ctx.Err()
	}
	f, err := os.CreateTemp(dir, ".started-*")
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write([]byte("{}\n")); err != nil {
		return err
	}
	close(created)
	select {
	case <-release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func removePodDirEntries(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) == 0 {
		t.Fatal("pod dir was empty before the ledger write")
	}
	for _, ent := range ents {
		if err := os.RemoveAll(filepath.Join(dir, ent.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostRebootFailsNeverPodsWithoutDial(t *testing.T) {
	leakcheck.Check(t)
	restore := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-now", Sec: 200, Usec: 1}, nil
	})
	t.Cleanup(restore)
	cache := t.TempDir()
	run := shortRunDir(t)
	for _, uid := range []string{"uid-a", "uid-b"} {
		plantPodDir(t, cache, uid)
		if err := supervisor.WriteStartedLedger(filepath.Join(cache, "pods", uid), supervisor.StartedLedger{
			PodUID:   uid,
			HostBoot: supervisor.HostBoot{ID: "boot-then", Sec: 100, Usec: 1},
		}); err != nil {
			t.Fatal(err)
		}
	}
	clk := NewVirtualClock(time.Unix(1_700_000_000, 0))
	var dials atomic.Int32
	inner := supervised.New(supervised.Options{
		RunDir:    run,
		Slots:     2,
		Deadman:   5 * time.Minute,
		VMRuntime: types.RuntimeFake,
		Dial: func(context.Context, int) (*supervisor.Client, error) {
			dials.Add(1)
			// The dead-man is five minutes on the fake clock. Recover
			// must return without this timer firing.
			_ = clk.NewTimer(5 * time.Minute)
			return nil, errors.New("dialed")
		},
	})
	startWall := time.Now()
	startClk := clk.Now()
	e := restartEngine(t, cache, inner)
	if time.Since(startWall) >= time.Second {
		t.Fatalf("Recover took %s", time.Since(startWall))
	}
	if clk.Now().Sub(startClk) >= time.Second {
		t.Fatalf("fake clock advanced %s during Recover", clk.Now().Sub(startClk))
	}
	if dials.Load() != 0 {
		t.Fatalf("dialed %d times for a rebooted host", dials.Load())
	}
	for _, name := range []string{"a", "b"} {
		uid := "uid-" + name
		pod := supPod(name, uid)
		pod.Status = runningStatus(1)
		if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(startWall) >= time.Second {
		t.Fatalf("settlement took %s", time.Since(startWall))
	}
	pa := waitFailedReason(t, e, "a", ReasonHostRebooted)
	pb := waitFailedReason(t, e, "b", ReasonHostRebooted)
	for _, p := range []*corev1.Pod{pa, pb} {
		c, ok := disruptionCond(p)
		if !ok || c.Status != corev1.ConditionTrue || c.Reason != ReasonDisruptionHostRebooted {
			t.Fatalf("%s disruption %+v", p.Name, c)
		}
	}
	for _, p := range []*corev1.Pod{pa, pb} {
		cs := containerStatus(p, "macos")
		if cs == nil || cs.RestartCount != 1 || cs.State.Terminated == nil || cs.State.Terminated.ExitCode == 0 {
			t.Fatalf("container %+v", cs)
		}
		if cs.State.Terminated.Reason != ReasonHostRebooted {
			t.Fatalf("terminated reason %q", cs.State.Terminated.Reason)
		}
	}
	if e.slots.Used() != 0 || e.slots.Free() != 2 {
		t.Fatalf("engine slots used %d free %d", e.slots.Used(), e.slots.Free())
	}
	if inner.HeldSlots() != 0 || inner.FreeSlots() != 2 {
		t.Fatalf("supervisor slots held %d free %d", inner.HeldSlots(), inner.FreeSlots())
	}
}

func TestHostRebootRestartsAlwaysPodOnce(t *testing.T) {
	leakcheck.Check(t)
	restore := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-now", Sec: 200}, nil
	})
	t.Cleanup(restore)
	cache := t.TempDir()
	const uid = "uid-always"
	plantPodDir(t, cache, uid)
	if err := supervisor.WriteStartedLedger(filepath.Join(cache, "pods", uid), supervisor.StartedLedger{
		PodUID:   uid,
		HostBoot: supervisor.HostBoot{ID: "boot-then", Sec: 100},
	}); err != nil {
		t.Fatal(err)
	}
	rt := fake.New()
	e := restartEngine(t, cache, rt)
	pod := samplePod("web", uid)
	pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
	pod.Status = runningStatus(2)
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "web", corev1.PodRunning)
	if p.Status.Reason == ReasonHostRebooted || p.Status.Reason == event.ReasonNodeRestarted {
		t.Fatalf("Always pod settled as %s", p.Status.Reason)
	}
	cs := containerStatus(p, "macos")
	if cs == nil || cs.RestartCount != 3 {
		t.Fatalf("restartCount %+v, want 3", cs)
	}
	if rt.Starts() != 1 {
		t.Fatalf("starts %d, want one replacement boot", rt.Starts())
	}
	if e.slots.Used() != 1 || e.slots.Free() != 1 {
		t.Fatalf("slots used %d free %d", e.slots.Used(), e.slots.Free())
	}
}

func TestLegacyLedgerKeepsNodeRestarted(t *testing.T) {
	leakcheck.Check(t)
	cache := t.TempDir()
	const uid = "uid-legacy"
	plantPodDir(t, cache, uid)
	if err := os.WriteFile(filepath.Join(cache, "pods", uid, "started"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := fake.New()
	e := restartEngine(t, cache, rt)
	pod := supPod("job", uid)
	pod.Status = runningStatus(0)
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitFailedReason(t, e, "job", event.ReasonNodeRestarted)
	if p.Status.Reason == ReasonHostRebooted {
		t.Fatal("legacy ledger was treated as a host reboot")
	}
	if rt.Starts() != 0 || e.slots.Used() != 0 {
		t.Fatalf("starts %d used %d", rt.Starts(), e.slots.Used())
	}
}

func TestSameBootRestartReadoptsWithoutWorkload(t *testing.T) {
	leakcheck.Check(t)
	restore := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-same", Sec: 50, Usec: 1}, nil
	})
	t.Cleanup(restore)
	dir := shortRunDir(t)
	s0 := startSup(t, dir, 0, true)
	s1 := startSup(t, dir, 1, true)
	var workloads atomic.Int32
	count := func(context.Context, guest.WorkloadReq) error {
		workloads.Add(1)
		return nil
	}
	s0.rt.WorkloadFn = count
	s1.rt.WorkloadFn = count
	cache := t.TempDir()
	e1, _ := supEngine(t, cache, dir, false)
	for _, spec := range []struct{ name, uid string }{{"a", "uid-a"}, {"b", "uid-b"}} {
		p := supPod(spec.name, spec.uid)
		p.Spec.Containers[0].Command = []string{"/usr/bin/job"}
		if err := e1.Create(context.Background(), p, Credentials{}); err != nil {
			t.Fatal(err)
		}
	}
	waitSupRunning(t, e1, "a")
	waitSupRunning(t, e1, "b")
	if workloads.Load() != 2 {
		t.Fatalf("workloads %d, want 2", workloads.Load())
	}
	for _, uid := range []string{"uid-a", "uid-b"} {
		led := waitStartedLedger(t, cache, uid)
		if led.ID != "boot-same" || led.Sec != 50 {
			t.Fatalf("ledger %+v", led)
		}
	}
	crashEngine(t, e1)

	e2, rt := supEngine(t, cache, dir, false)
	t.Cleanup(func() { _ = e2.Close() })
	for _, spec := range []struct{ name, uid string }{{"a", "uid-a"}, {"b", "uid-b"}} {
		p := replaySupPod(spec.name, spec.uid)
		p.Spec.Containers[0].Command = []string{"/usr/bin/job"}
		if err := e2.Create(context.Background(), p, Credentials{}); err != nil {
			t.Fatal(err)
		}
	}
	pa := waitSupRunning(t, e2, "a")
	pb := waitSupRunning(t, e2, "b")
	if pa.Status.Reason == ReasonHostRebooted || pb.Status.Reason == ReasonHostRebooted {
		t.Fatalf("same boot marked rebooted: %s %s", pa.Status.Reason, pb.Status.Reason)
	}
	if workloads.Load() != 2 {
		t.Fatalf("workload ran again: %d calls, want 2", workloads.Load())
	}
	if s0.rt.Starts()+s1.rt.Starts() != 2 {
		t.Fatalf("starts %d+%d", s0.rt.Starts(), s1.rt.Starts())
	}
	if e2.slots.Used() != 2 || rt.HeldSlots() != 2 || rt.FreeSlots() != 0 {
		t.Fatalf("engine used %d supervisor held %d free %d", e2.slots.Used(), rt.HeldSlots(), rt.FreeSlots())
	}
}

func TestSimulatedRebootFailsBothPods(t *testing.T) {
	leakcheck.Check(t)
	restore := supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-same", Sec: 50, Usec: 1}, nil
	})
	t.Cleanup(restore)
	dir := shortRunDir(t)
	s0 := startSup(t, dir, 0, true)
	s1 := startSup(t, dir, 1, true)
	cache := t.TempDir()
	e1, _ := supEngine(t, cache, dir, false)
	for _, spec := range []struct{ name, uid string }{{"a", "uid-a"}, {"b", "uid-b"}} {
		p := supPod(spec.name, spec.uid)
		p.Spec.Containers[0].Command = []string{"/usr/bin/job"}
		if err := e1.Create(context.Background(), p, Credentials{}); err != nil {
			t.Fatal(err)
		}
	}
	waitSupRunning(t, e1, "a")
	waitSupRunning(t, e1, "b")
	_ = waitStartedLedger(t, cache, "uid-a")
	_ = waitStartedLedger(t, cache, "uid-b")
	crashEngine(t, e1)
	s0.cancel()
	s1.cancel()
	select {
	case <-s0.done:
	case <-time.After(5 * time.Second):
		t.Fatal("slot 0 did not exit")
	}
	select {
	case <-s1.done:
	case <-time.After(5 * time.Second):
		t.Fatal("slot 1 did not exit")
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	restore()
	restore = supervisor.TestingSetHostBoot(func() (supervisor.HostBoot, error) {
		return supervisor.HostBoot{ID: "boot-after", Sec: 90, Usec: 2}, nil
	})
	t.Cleanup(restore)

	clk := NewVirtualClock(time.Unix(1_700_000_000, 0))
	var dials atomic.Int32
	inner := supervised.New(supervised.Options{
		RunDir:        dir,
		Slots:         2,
		Deadman:       5 * time.Minute,
		VMRuntime:     types.RuntimeFake,
		BinaryVersion: "agent-test",
		Dial: func(context.Context, int) (*supervisor.Client, error) {
			dials.Add(1)
			// Armed, not waited on: a Recover that dials is already a
			// failure, and it must not need this 5 minute timer.
			_ = clk.NewTimer(5 * time.Minute)
			return nil, errors.New("dialed")
		},
	})
	startWall := time.Now()
	startClk := clk.Now()
	e2 := restartEngine(t, cache, inner)
	for _, spec := range []struct{ name, uid string }{{"a", "uid-a"}, {"b", "uid-b"}} {
		p := supPod(spec.name, spec.uid)
		p.Spec.Containers[0].Command = []string{"/usr/bin/job"}
		p.Status = runningStatus(0)
		if err := e2.Create(context.Background(), p, Credentials{}); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(startWall) >= time.Second {
		t.Fatalf("reboot settlement took %s", time.Since(startWall))
	}
	if clk.Now().Sub(startClk) >= time.Second {
		t.Fatalf("fake clock advanced %s", clk.Now().Sub(startClk))
	}
	if dials.Load() != 0 {
		t.Fatalf("dialed %d times after reboot", dials.Load())
	}
	waitFailedReason(t, e2, "a", ReasonHostRebooted)
	waitFailedReason(t, e2, "b", ReasonHostRebooted)
	if e2.slots.Used() != 0 || e2.slots.Free() != 2 {
		t.Fatalf("engine slots used %d free %d", e2.slots.Used(), e2.slots.Free())
	}
	if inner.HeldSlots() != 0 || inner.FreeSlots() != 2 {
		t.Fatalf("supervisor slots held %d free %d", inner.HeldSlots(), inner.FreeSlots())
	}
}

func waitStartedLedger(t *testing.T, cache, uid string) supervisor.StartedLedger {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		led, err := supervisor.ReadStartedLedger(filepath.Join(cache, "pods", uid))
		if err == nil && led.Recorded() {
			return led
		}
		last = err
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("started ledger for %s: %v", uid, last)
	return supervisor.StartedLedger{}
}
