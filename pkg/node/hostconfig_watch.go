package node

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
)

func watchHostConfigAnnotations(ctx context.Context, cs kubernetes.Interface, name string, out chan<- map[string]string) {
	defer close(out)
	backoff := time.Second
	for ctx.Err() == nil {
		node, err := cs.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		if !sendAnnotations(ctx, out, node.Annotations) {
			return
		}
		w, err := cs.CoreV1().Nodes().Watch(ctx, metav1.ListOptions{
			FieldSelector:   fields.OneTermEqualSelector("metadata.name", name).String(),
			ResourceVersion: node.ResourceVersion,
		})
		if err != nil {
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		watchClosed := false
		for !watchClosed {
			select {
			case <-ctx.Done():
				w.Stop()
				return
			case ev, ok := <-w.ResultChan():
				if !ok {
					w.Stop()
					watchClosed = true
					break
				}
				n, ok := ev.Object.(*corev1.Node)
				if !ok || n == nil {
					continue
				}
				if !sendAnnotations(ctx, out, n.Annotations) {
					w.Stop()
					return
				}
			}
		}
	}
}

func sendAnnotations(ctx context.Context, out chan<- map[string]string, ann map[string]string) bool {
	cp := map[string]string{}
	for k, v := range ann {
		cp[k] = v
	}
	select {
	case <-ctx.Done():
		return false
	case out <- cp:
		return true
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}
