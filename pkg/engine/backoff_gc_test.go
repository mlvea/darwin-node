package engine

import (
	"context"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
)

// Delete drops a sidecar backoff entry keyed by the pod UID. client-go GC
// only drops entries that have been stable for twice the cap, so a fresh
// entry would otherwise survive for the life of the process.
func TestDeleteDropsSidecarBackoff(t *testing.T) {
	rt := fake.New()
	e := sidecarEngine(t, rt, sidecar.None{})
	const uid = "uid-bo-gc"
	if err := e.Create(context.Background(), samplePod("hy", uid), Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "hy", corev1.PodRunning)
	key := uid + "/macos"
	e.sidecarBackOff.Next(key, time.Now())
	if e.sidecarBackOff.Get(key) == 0 {
		t.Fatal("backoff was not armed")
	}
	if err := e.Delete(context.Background(), "default", "hy", 0); err != nil {
		t.Fatal(err)
	}
	if d := e.sidecarBackOff.Get(key); d != 0 {
		t.Fatalf("backoff entry survived pod delete: %s", d)
	}
}
