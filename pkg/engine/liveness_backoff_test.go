package engine

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/runtime/fake"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
)

// A liveness failure ends the pod. It does not start the VM again, and it
// does not arm a crash-loop backoff.
func TestLivenessBackoffDoesNotFailAtSix(t *testing.T) {
	rt := fake.New()
	rt.ExecFn = func(_ context.Context, req guest.ExecReq, _ io.Reader, _, _ io.Writer) (int, error) {
		if len(req.Argv) > 0 && req.Argv[0] == "dead" {
			return 1, nil
		}
		return 0, nil
	}
	e := sidecarEngine(t, rt, sidecar.None{})
	pod := samplePod("lv", "uid-live-backoff")
	pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
	pod.Spec.Containers[0].LivenessProbe = &corev1.Probe{
		ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"dead"}}},
		PeriodSeconds:    1,
		TimeoutSeconds:   1,
		FailureThreshold: 1,
	}
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "lv", corev1.PodFailed)
	if rt.Starts() != 1 {
		t.Fatalf("starts=%d, liveness started the VM again", rt.Starts())
	}
	if strings.Contains(p.Status.Reason, "CrashLoop") || strings.Contains(p.Status.Message, "back-off") {
		t.Fatalf("reason %q message %q", p.Status.Reason, p.Status.Message)
	}
	if e.slots.Used() != 0 {
		t.Fatalf("slots=%d", e.slots.Used())
	}
}

func TestLivenessBackoffResetsAfterHealthyRunning(t *testing.T) {
	rt := fake.New()
	rt.ExecFn = func(_ context.Context, req guest.ExecReq, _ io.Reader, _, _ io.Writer) (int, error) {
		if len(req.Argv) > 0 && req.Argv[0] == "dead" {
			return 1, nil
		}
		return 0, nil
	}
	e := sidecarEngine(t, rt, sidecar.None{})
	pod := samplePod("lv", "uid-live-reset")
	pod.Spec.RestartPolicy = corev1.RestartPolicyOnFailure
	pod.Spec.Containers[0].LivenessProbe = &corev1.Probe{
		ProbeHandler:     corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"dead"}}},
		PeriodSeconds:    1,
		TimeoutSeconds:   1,
		FailureThreshold: 1,
	}
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	p := waitPhase(t, e, "default", "lv", corev1.PodFailed)
	if rt.Starts() != 1 || e.slots.Used() != 0 {
		t.Fatalf("starts=%d slots=%d message=%q", rt.Starts(), e.slots.Used(), p.Status.Message)
	}
}
