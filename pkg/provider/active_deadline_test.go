package provider

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/internal/leakcheck"
	"github.com/mlvea/darwin-node/pkg/capacity"
	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/engine"
	"github.com/mlvea/darwin-node/pkg/node"
	rtfake "github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
)

type admitEvent struct {
	kind   string
	reason string
	slots  int
}

type admitLog struct {
	mu    sync.Mutex
	slots func() int
	ev    []admitEvent
}

func (l *admitLog) Normal(_ context.Context, reason, _ string) { l.add("Normal", reason) }
func (l *admitLog) Warn(_ context.Context, reason, _ string)   { l.add("Warning", reason) }

func (l *admitLog) add(kind, reason string) {
	n := -1
	if l.slots != nil {
		n = l.slots()
	}
	l.mu.Lock()
	l.ev = append(l.ev, admitEvent{kind: kind, reason: reason, slots: n})
	l.mu.Unlock()
}

func (l *admitLog) find(reason string) (admitEvent, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range l.ev {
		if ev.reason == reason {
			return ev, true
		}
	}
	return admitEvent{}, false
}

func TestProviderAnnouncesDeadlineBeforeCreate(t *testing.T) {
	prev := config.MaxActiveDeadline()
	t.Cleanup(func() { config.SetMaxActiveDeadline(prev) })
	config.SetMaxActiveDeadline(90 * time.Minute)

	t.Run("unset", func(t *testing.T) {
		p, log := deadlineProvider(t)
		pod := deadlinePod("unset", "uid-unset")
		if err := p.CreatePod(context.Background(), pod); err != nil {
			t.Fatal(err)
		}
		if pod.Spec.ActiveDeadlineSeconds != nil {
			t.Fatalf("provider wrote activeDeadlineSeconds=%d", *pod.Spec.ActiveDeadlineSeconds)
		}
		ev, ok := log.find(engine.ReasonActiveDeadlineDefaulted)
		if !ok || ev.kind != "Normal" || ev.slots != 0 {
			t.Fatalf("defaulted event %+v, want Normal with no slot", ev)
		}
	})
	t.Run("huge", func(t *testing.T) {
		p, log := deadlineProvider(t)
		huge := int64(24 * time.Hour / time.Second)
		pod := deadlinePod("huge", "uid-huge")
		pod.Spec.ActiveDeadlineSeconds = &huge
		if err := p.CreatePod(context.Background(), pod); err != nil {
			t.Fatal(err)
		}
		if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != huge {
			t.Fatalf("provider rewrote the spec: %+v", pod.Spec.ActiveDeadlineSeconds)
		}
		ev, ok := log.find(engine.ReasonActiveDeadlineClamped)
		if !ok || ev.kind != "Warning" || ev.slots != 0 {
			t.Fatalf("clamped event %+v, want Warning with no slot", ev)
		}
	})
}

func deadlineProvider(t *testing.T) (*Provider, *admitLog) {
	t.Helper()
	leakcheck.Check(t)
	slots, err := capacity.New(2)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.CacheDir = t.TempDir()
	cfg.Runtime = "fake"
	cfg.AllowNATWorkloads = true
	cfg.AgentReadyTimeout = 2 * time.Second
	log := &admitLog{slots: slots.Used}
	eng := engine.New(cfg, slots, rtfake.New(), sidecar.None{}, log, "10.0.0.8")
	joinEngineAfterTempDir(t, eng)
	p := New(cfg, eng, node.Inventory{
		Host: node.Host{LogicalCPUs: 8, MemoryBytes: 16 << 30, DiskBytes: 100 << 30},
		Cfg:  cfg,
	}, log)
	return p, log
}

func deadlinePod(name, uid string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: k8stypes.UID(uid)},
		Spec:       corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "macos", Image: "local/macos:test"}}},
	}
}
