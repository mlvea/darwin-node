package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/mlvea/darwin-node/pkg/sidecar"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const sidecarListTimeout = 2 * time.Second

// Kubelet restarts a container immediately the first time it exits, then
// waits 10s, 20s, 40s, and so on, capped at 5 minutes. client-go resets the
// factor after the container has been stable for twice that cap.
const (
	sidecarRestartBackoff    = 10 * time.Second
	sidecarRestartBackoffMax = 300 * time.Second
	crashLoopBackOffReason   = "CrashLoopBackOff"
)

// sidecarWait is the container's current Waiting state, when a restart is
// delayed. An empty reason means there is no delay.
type sidecarWait struct {
	reason  string
	message string
}

func sidecarContainerStatuses(containers []corev1.Container, cached []sidecar.Status, restarts map[string]int32, last map[string]*corev1.ContainerStateTerminated, start map[string]*sidecarStartState, waits map[string]sidecarWait) []corev1.ContainerStatus {
	byName := make(map[string]sidecar.Status, len(cached))
	for _, s := range cached {
		byName[s.Name] = s
	}
	out := make([]corev1.ContainerStatus, 0, len(containers))
	for _, c := range containers {
		s := byName[c.Name]
		run := s.State == "running"
		started := sidecarStarted(s)
		ready := run
		if hasStartupProbe(c) {
			started = sidecarStartupPassed(start[c.Name], s)
			ready = run && started
		}
		if hasReadinessProbe(c) {
			passed := sidecarReadyPassed(start[c.Name], s)
			if hasStartupProbe(c) {
				ready = run && started && passed
			} else {
				ready = run && passed
			}
		}
		st := corev1.ContainerStatus{Name: c.Name, Image: c.Image, Ready: ready, Started: &started, ContainerID: s.ID, RestartCount: restarts[c.Name]}
		if prev := last[c.Name]; prev != nil {
			cp := *prev
			st.LastTerminationState.Terminated = &cp
		}
		switch {
		case run:
			st.State.Running = &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(s.StartedAt)}
		case waits[c.Name].reason != "":
			w := waits[c.Name]
			st.State.Waiting = &corev1.ContainerStateWaiting{Reason: w.reason, Message: w.message}
		case s.State == "terminated":
			st.State.Terminated = &corev1.ContainerStateTerminated{ExitCode: int32(s.ExitCode), Message: s.Error}
		default:
			st.State.Waiting = &corev1.ContainerStateWaiting{Reason: "Waiting"}
		}
		out = append(out, st)
	}
	return out
}

// refreshSidecarStatus snapshots sidecar.List into rec without holding rec.mu during I/O.
func (e *Engine) refreshSidecarStatus(ctx context.Context, rec *podRecord) {
	rec.mu.Lock()
	pod := rec.pod
	rec.mu.Unlock()
	if pod == nil || len(pod.Spec.Containers) <= 1 {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, sidecarListTimeout)
	defer cancel()
	list, err := e.sidecar.List(lctx, pod.Namespace, pod.Name)
	if err != nil {
		return
	}
	rec.mu.Lock()
	rec.sidecarStatuses = list
	rec.mu.Unlock()
}

// sidecarStarted reports whether this sidecar has entered running.
// Ready stays "running now". A later exit does not clear Started.
// A startup probe replaces this bit until that probe has passed.
func sidecarStarted(s sidecar.Status) bool {
	if s.State == "running" {
		return true
	}
	return s.State == "terminated" && !s.StartedAt.IsZero()
}

// sidecarsRunningLocked reports whether every hybrid sidecar is running.
// The caller holds rec.mu. A pod with no sidecars is running.
func sidecarsRunningLocked(rec *podRecord) bool {
	if rec.pod == nil || len(rec.pod.Spec.Containers) < 2 {
		return true
	}
	byName := make(map[string]sidecar.Status, len(rec.sidecarStatuses))
	for _, st := range rec.sidecarStatuses {
		byName[st.Name] = st
	}
	for _, c := range rec.pod.Spec.Containers[1:] {
		st, ok := byName[c.Name]
		if !ok || st.State != "running" {
			return false
		}
	}
	return true
}

func sidecarDownMessageLocked(rec *podRecord) string {
	byName := make(map[string]sidecar.Status, len(rec.sidecarStatuses))
	for _, st := range rec.sidecarStatuses {
		byName[st.Name] = st
	}
	for _, c := range rec.pod.Spec.Containers[1:] {
		st, ok := byName[c.Name]
		if ok && st.State == "running" {
			continue
		}
		if ok && st.State == "terminated" {
			return fmt.Sprintf("sidecar %s exited %d", c.Name, st.ExitCode)
		}
		if !ok {
			return fmt.Sprintf("sidecar %s has no status", c.Name)
		}
		return fmt.Sprintf("sidecar %s is %s", c.Name, st.State)
	}
	return "sidecar not running"
}

// sidecarExitFailsPod reports whether this exit is terminal. Always restarts
// on any exit. OnFailure restarts a non-zero exit. Never does not, and a
// non-zero exit fails the pod. A zero exit completed successfully.
func sidecarExitFailsPod(policy corev1.RestartPolicy, exitCode int) bool {
	return exitCode != 0 && policy == corev1.RestartPolicyNever
}

// sidecarShouldRestart reports whether a terminated sidecar is started again.
// An empty policy is Always, which is the Kubernetes default.
func sidecarShouldRestart(policy corev1.RestartPolicy, exitCode int) bool {
	switch policy {
	case "", corev1.RestartPolicyAlways:
		return true
	case corev1.RestartPolicyOnFailure:
		return exitCode != 0
	default:
		return false
	}
}

// noteSidecarExit fails the pod when a hybrid sidecar has exited and the
// restart policy will not bring it back. False means the caller must stop.
func (e *Engine) noteSidecarExit(rec *podRecord) bool {
	rec.mu.Lock()
	pod := rec.pod
	phase := rec.phase
	statuses := append([]sidecar.Status(nil), rec.sidecarStatuses...)
	rec.mu.Unlock()
	if pod == nil || len(pod.Spec.Containers) < 2 {
		return true
	}
	if phase != corev1.PodPending && phase != corev1.PodRunning {
		return true
	}
	byName := make(map[string]sidecar.Status, len(statuses))
	for _, st := range statuses {
		byName[st.Name] = st
	}
	for _, c := range pod.Spec.Containers[1:] {
		st, ok := byName[c.Name]
		if !ok || st.State != "terminated" || !sidecarExitFailsPod(pod.Spec.RestartPolicy, st.ExitCode) {
			continue
		}
		err := fmt.Errorf("sidecar %s exited %d", c.Name, st.ExitCode)
		if st.Error != "" {
			err = fmt.Errorf("sidecar %s exited %d: %s", c.Name, st.ExitCode, st.Error)
		}
		e.fail(rec, err)
		return false
	}
	return true
}

// restartExitedSidecars fails the pod when a sidecar exit would have
// started that container again. The VM slot is released with the pod.
// The caller must stop when this is false.
func (e *Engine) restartExitedSidecars(ctx context.Context, rec *podRecord) bool {
	rec.mu.Lock()
	if rec.pod == nil || len(rec.pod.Spec.Containers) < 2 {
		rec.mu.Unlock()
		return true
	}
	if rec.phase != corev1.PodPending && rec.phase != corev1.PodRunning {
		rec.mu.Unlock()
		return true
	}
	pod := rec.pod.DeepCopy()
	statuses := append([]sidecar.Status(nil), rec.sidecarStatuses...)
	rec.mu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	byName := make(map[string]sidecar.Status, len(statuses))
	for _, st := range statuses {
		byName[st.Name] = st
	}
	for _, c := range pod.Spec.Containers[1:] {
		st, ok := byName[c.Name]
		if !ok || st.State != "terminated" || !sidecarShouldRestart(pod.Spec.RestartPolicy, st.ExitCode) {
			continue
		}
		err := fmt.Errorf("sidecar %s exited %d; in-place restart is not supported", c.Name, st.ExitCode)
		if st.Error != "" {
			err = fmt.Errorf("sidecar %s exited %d; in-place restart is not supported: %s", c.Name, st.ExitCode, st.Error)
		}
		e.fail(rec, err)
		return false
	}
	return true
}
