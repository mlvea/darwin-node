package netpolicy

import (
	"context"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

type memSource struct {
	mu     sync.Mutex
	world  World
	events chan struct{}
}

func newMemSource(world World) *memSource {
	return &memSource{world: world, events: make(chan struct{}, 1)}
}

func (m *memSource) Start(context.Context) error { return nil }

func (m *memSource) Events() <-chan struct{} { return m.events }

func (m *memSource) List(context.Context) (World, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.world, nil
}

func (m *memSource) set(world World) {
	m.mu.Lock()
	m.world = world
	m.mu.Unlock()
	select {
	case m.events <- struct{}{}:
	default:
	}
}

type compileLog struct {
	mu      sync.Mutex
	emitted []bool
	cycles  int
	snaps   []Snapshot
}

func (l *compileLog) onCompiled(snap Snapshot, emitted bool) {
	l.mu.Lock()
	l.emitted = append(l.emitted, emitted)
	if emitted {
		l.snaps = append(l.snaps, snap)
	}
	l.mu.Unlock()
}

func (l *compileLog) onCycle(int) {
	l.mu.Lock()
	l.cycles++
	l.mu.Unlock()
}

func (l *compileLog) waitCycle(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		got := l.cycles
		l.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("cycles = %d, want at least %d", l.cycleCount(), n)
}

func (l *compileLog) snapshotCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.snaps)
}

func (l *compileLog) cycleCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cycles
}

func (l *compileLog) lastEmitted() (Snapshot, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.snaps) == 0 {
		return Snapshot{}, false
	}
	return l.snaps[len(l.snaps)-1], true
}

func TestCompilerEmitsPerPodAndSkipsUnchanged(t *testing.T) {
	here := testPod("default", "ci", "10.0.0.8", map[string]string{"app": "ci"})
	here.Spec.NodeName = "mac"
	other := testPod("default", "else", "10.0.0.9", nil)
	other.Spec.NodeName = "other"
	src := newMemSource(World{Pods: []*corev1.Pod{other, here}})
	log := &compileLog{}
	c := NewCompiler(src, Options{
		NodeName:   "mac",
		Debounce:   15 * time.Millisecond,
		OnCompiled: log.onCompiled,
		OnCycle:    log.onCycle,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("compiler did not stop")
		}
	})

	log.waitCycle(t, 1)
	if log.snapshotCount() != 1 {
		t.Fatalf("snapshots %d, want the pod on this node only", log.snapshotCount())
	}
	first, ok := log.lastEmitted()
	if !ok || first.Generation != 1 || first.Pod.Name != "ci" || first.Egress.Mode != EgressAllowPublic {
		t.Fatalf("first snapshot %+v", first)
	}
	select {
	case got := <-c.Snapshots():
		if got.Hash != first.Hash || got.Generation != 1 {
			t.Fatalf("channel snapshot %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot channel was empty")
	}

	cycles := log.cycleCount()
	here.Annotations = map[string]string{"note": "same policy"}
	src.set(World{Pods: []*corev1.Pod{here, other}})
	log.waitCycle(t, cycles+1)
	if log.snapshotCount() != 1 {
		t.Fatalf("unchanged inputs emitted %d snapshots", log.snapshotCount())
	}

	deny := testPolicy("default", "deny", networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "ci"}},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
	})
	src.set(World{Pods: []*corev1.Pod{here}, NetworkPolicies: []*networkingv1.NetworkPolicy{deny}})
	log.waitCycle(t, cycles+2)
	second, ok := log.lastEmitted()
	if !ok || second.Generation != 2 || second.Hash == first.Hash || second.Egress.Mode != EgressDeny {
		t.Fatalf("second snapshot gen=%d mode=%s hash=%s", second.Generation, second.Egress.Mode, second.Hash)
	}

	also := testPod("default", "other-slot", "10.0.0.7", nil)
	also.Spec.NodeName = "mac"
	src.set(World{Pods: []*corev1.Pod{also, here}, NetworkPolicies: []*networkingv1.NetworkPolicy{deny}})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && log.snapshotCount() < 3 {
		time.Sleep(5 * time.Millisecond)
	}
	if log.snapshotCount() != 3 {
		t.Fatalf("snapshots %d, want a new pod without re-sending the unchanged one", log.snapshotCount())
	}
}

func TestCompilerInformerEmitsWhenPolicyArrives(t *testing.T) {
	pod := testPod("default", "ci", "10.0.0.8", nil)
	pod.Spec.NodeName = "mac"
	client := k8sfake.NewSimpleClientset(pod)
	log := &compileLog{}
	c := NewCompiler(NewInformerSource(client, 0), Options{
		NodeName:   "mac",
		Debounce:   10 * time.Millisecond,
		OnCompiled: log.onCompiled,
		OnCycle:    log.onCycle,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("compiler did not stop")
		}
	})

	log.waitCycle(t, 1)
	first, ok := log.lastEmitted()
	if !ok || first.Egress.Mode != EgressAllowPublic {
		t.Fatalf("initial snapshot %+v ok=%v", first, ok)
	}
	_, err := client.NetworkingV1().NetworkPolicies("default").Create(ctx, testPolicy("default", "deny", networkingv1.NetworkPolicySpec{
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
	}), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := log.lastEmitted()
		if ok && snap.Generation >= 2 && snap.Egress.Mode == EgressDeny && snap.Hash != first.Hash {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap, _ := log.lastEmitted()
	t.Fatalf("informer did not emit the deny snapshot, last gen=%d mode=%s", snap.Generation, snap.Egress.Mode)
}

func TestForwardPublishesUntilClosed(t *testing.T) {
	snaps := make(chan Snapshot, 2)
	snaps <- Snapshot{Pod: PodRef{Name: "a"}, Hash: "one"}
	snaps <- Snapshot{Pod: PodRef{Name: "b"}, Hash: "two"}
	close(snaps)
	var got []string
	err := Forward(context.Background(), snaps, PublishFunc(func(_ context.Context, snap Snapshot) error {
		got = append(got, snap.Pod.Name)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("published %v", got)
	}
	if err := Forward(context.Background(), nil, nil); err == nil {
		t.Fatal("nil publisher error = nil")
	}
}

// PublishFunc adapts a function to Publisher.
type PublishFunc func(context.Context, Snapshot) error

func (f PublishFunc) Publish(ctx context.Context, snap Snapshot) error { return f(ctx, snap) }
