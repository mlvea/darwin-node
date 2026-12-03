package node

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/mlvea/darwin-node/pkg/hostconfig"

	"k8s.io/client-go/kubernetes"
)

const (
	// DefaultHostConfigInterval is how often the fingerprint is recomputed
	// when the flag is left at its default.
	DefaultHostConfigInterval = 5 * time.Minute
	hostConfigProbeBudget     = 20 * time.Second
)

// HostConfigLoop is the background recompute. Start returns immediately.
// The first probe runs in the background so node startup does not wait
// on pmset or sysctl.
type HostConfigLoop struct {
	Interval     time.Duration
	Ring         string
	AgentVersion string
	GuestProto   string
	Compute      func(context.Context) (hostconfig.Report, error)
	// Annotations is an optional stream of the node's annotation map.
	// A nil channel means desired-config-hash is never observed.
	Annotations <-chan map[string]string
	Gauge       func(float64)
}

// StartHostConfig binds the loop to p and returns. p may be published
// before the first probe finishes; the condition is Unknown until then.
func StartHostConfig(ctx context.Context, p *StatusProvider, loop HostConfigLoop) {
	if p == nil || loop.Compute == nil {
		return
	}
	if loop.Interval <= 0 {
		loop.Interval = DefaultHostConfigInterval
	}
	st := &hostConfigState{
		ring:    loop.Ring,
		version: loop.AgentVersion,
		proto:   loop.GuestProto,
		gauge:   loop.Gauge,
	}
	bindHostConfig(p, st)
	go runHostConfig(ctx, st, loop)
}

func runHostConfig(ctx context.Context, st *hostConfigState, loop HostConfigLoop) {
	var probing atomic.Bool
	recompute := func() {
		if !probing.CompareAndSwap(false, true) {
			return
		}
		defer probing.Store(false)
		cctx, cancel := context.WithTimeout(ctx, hostConfigProbeBudget)
		defer cancel()
		rep, err := loop.Compute(cctx)
		if err != nil {
			slog.Warn("host config fingerprint", "err", err)
			return
		}
		st.mu.Lock()
		st.report = rep
		st.mu.Unlock()
		kickHostConfigPublish()
	}
	go func() {
		// Drop a kick that arrived before this loop existed. The first
		// recompute covers it. A kick during that probe stays queued.
		select {
		case <-hostConfigRecompute:
		default:
		}
		recompute()
		t := time.NewTicker(loop.Interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				recompute()
			case <-hostConfigRecompute:
				recompute()
			}
		}
	}()
	if loop.Annotations == nil {
		return
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ann, ok := <-loop.Annotations:
				if !ok {
					return
				}
				st.noteAnnotations(ann)
			}
		}
	}()
}

// WatchHostConfigAnnotations returns annotation maps for name. The first
// value is a get, so a hash that is already on the node is visible
// without waiting for a watch event. A nil client returns a nil channel.
func WatchHostConfigAnnotations(ctx context.Context, cs kubernetes.Interface, name string) <-chan map[string]string {
	if cs == nil || name == "" {
		return nil
	}
	out := make(chan map[string]string, 1)
	go watchHostConfigAnnotations(ctx, cs, name, out)
	return out
}
