package engine

import (
	corev1 "k8s.io/api/core/v1"
)

const (
	// ReasonDisruptionVMStartFailed is a Virtualization.framework create
	// or start error.
	ReasonDisruptionVMStartFailed = "VMStartFailed"
	// ReasonDisruptionSupervisorLost is a supervisor process that exited.
	ReasonDisruptionSupervisorLost = "SupervisorLost"
	// ReasonDisruptionVMFailed is a VM that stopped without a guest exit.
	ReasonDisruptionVMFailed = "VMFailed"
	// ReasonDisruptionHostShutdown is set when the node drains.
	ReasonDisruptionHostShutdown = "HostShutdown"
	// ReasonDisruptionHostRebooted is a pod settled after a host reboot.
	ReasonDisruptionHostRebooted = "HostRebooted"
)

func disruptionMessage(cause string) string {
	return cause + "; a Job podFailurePolicy rule on DisruptionTarget can retry this without counting a user failure"
}

func (e *Engine) markDisruption(rec *podRecord, reason, message string) {
	if e == nil || rec == nil {
		return
	}
	rec.mu.Lock()
	rec.disruptionReason = reason
	rec.disruptionMessage = message
	rec.mu.Unlock()
}

func (e *Engine) clearDisruption(rec *podRecord) {
	if e == nil || rec == nil {
		return
	}
	rec.mu.Lock()
	rec.disruptionReason = ""
	rec.disruptionMessage = ""
	rec.mu.Unlock()
}

// stampHostShutdown marks every pod before Drain stops it, so a status
// read during Stop still shows DisruptionTarget.
func (e *Engine) stampHostShutdown() {
	if e == nil {
		return
	}
	e.mu.RLock()
	recs := make([]*podRecord, 0, len(e.pods))
	for _, rec := range e.pods {
		recs = append(recs, rec)
	}
	e.mu.RUnlock()
	msg := disruptionMessage("the host is shutting down")
	for _, rec := range recs {
		rec.mu.Lock()
		phase := rec.phase
		rec.mu.Unlock()
		// A pod that already finished is a user result. Adding
		// DisruptionTarget there would let podFailurePolicy ignore it.
		if phase == corev1.PodSucceeded || phase == corev1.PodFailed {
			continue
		}
		e.markDisruption(rec, ReasonDisruptionHostShutdown, msg)
	}
}
