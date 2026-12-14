package provider

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// ReasonRestartPolicyNotNever is a pod whose restartPolicy is not Never.
	ReasonRestartPolicyNotNever = "RestartPolicyNotNever"
	// ReasonDisallowedOwner is an owner that is not a run-to-completion workload.
	ReasonDisallowedOwner = "DisallowedOwner"
	// ReasonSidecarUnsupported is a host sidecar, init container, or ephemeral container.
	ReasonSidecarUnsupported = "SidecarUnsupported"
	// ReasonReadinessProbeUnsupported is any readinessProbe.
	ReasonReadinessProbeUnsupported = "ReadinessProbeUnsupported"
	// ReasonHostPortUnsupported is a container port with hostPort set.
	ReasonHostPortUnsupported = "HostPortUnsupported"
	// ReasonHostProbeUnsupported is an httpGet, tcpSocket, or grpc probe.
	ReasonHostProbeUnsupported = "HostProbeUnsupported"
)

// decideRunContract rejects pods that are not run-to-completion. A macOS
// VM slot cannot be restarted in place, so only restartPolicy Never is
// admitted, and only for a bare pod or an owner that runs a job to
// completion. The first mismatch wins.
func decideRunContract(pod *corev1.Pod) *admissionError {
	if pod == nil {
		return nil
	}
	if pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
		return &admissionError{
			Reason:  ReasonRestartPolicyNotNever,
			Message: fmt.Sprintf("spec.restartPolicy must be Never (got %q)", pod.Spec.RestartPolicy),
		}
	}
	for _, ref := range pod.OwnerReferences {
		if ownerAllowed(ref) {
			continue
		}
		return &admissionError{Reason: ReasonDisallowedOwner, Message: ownerMessage(ref.APIVersion, ref.Kind)}
	}
	for i, c := range pod.Spec.Containers {
		if i == 0 {
			continue
		}
		return &admissionError{
			Reason:  ReasonSidecarUnsupported,
			Message: fmt.Sprintf("spec.containers[%s] is a host sidecar; darwin-node runs one macOS VM container", c.Name),
		}
	}
	for _, c := range pod.Spec.InitContainers {
		return &admissionError{
			Reason:  ReasonSidecarUnsupported,
			Message: fmt.Sprintf("spec.initContainers[%s] runs on the host; host sidecars and init containers are not supported", c.Name),
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		return &admissionError{
			Reason:  ReasonSidecarUnsupported,
			Message: fmt.Sprintf("spec.ephemeralContainers[%s] is not supported", c.Name),
		}
	}
	return containerRunContract(pod)
}

func ownerAllowed(ref metav1.OwnerReference) bool {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil {
		return false
	}
	switch ref.Kind {
	case "Job":
		return gv.Group == "batch"
	case "Workflow":
		return gv.Group == "argoproj.io"
	case "TaskRun":
		return gv.Group == "tekton.dev"
	case "EphemeralRunner":
		return gv.Group == "actions.github.com"
	default:
		return false
	}
}

func ownerMessage(apiVersion, kind string) string {
	switch kind {
	case "Deployment", "ReplicaSet", "StatefulSet", "DaemonSet":
		return fmt.Sprintf("owner %s %s is not a run-to-completion workload", apiVersion, kind)
	default:
		return fmt.Sprintf("owner %s %s is not allowed; darwin pods are run-to-completion (batch/Job, argoproj.io/Workflow, tekton.dev/TaskRun, actions.github.com/EphemeralRunner, or no owner)", apiVersion, kind)
	}
}

func containerRunContract(pod *corev1.Pod) *admissionError {
	for i := range pod.Spec.Containers {
		if err := oneContainerContract(containerPath("containers", pod.Spec.Containers[i].Name, i), &pod.Spec.Containers[i]); err != nil {
			return err
		}
	}
	for i := range pod.Spec.InitContainers {
		if err := oneContainerContract(containerPath("initContainers", pod.Spec.InitContainers[i].Name, i), &pod.Spec.InitContainers[i]); err != nil {
			return err
		}
	}
	return nil
}

func oneContainerContract(path string, c *corev1.Container) *admissionError {
	if c.ReadinessProbe != nil {
		return &admissionError{
			Reason:  ReasonReadinessProbeUnsupported,
			Message: path + ".readinessProbe is not supported",
		}
	}
	for i, port := range c.Ports {
		if port.HostPort == 0 {
			continue
		}
		id := port.Name
		if id == "" {
			id = fmt.Sprintf("%d", i)
		}
		return &admissionError{
			Reason:  ReasonHostPortUnsupported,
			Message: fmt.Sprintf("%s.ports[%s].hostPort is not supported", path, id),
		}
	}
	if err := hostSideProbe(path+".livenessProbe", c.LivenessProbe); err != nil {
		return err
	}
	return hostSideProbe(path+".startupProbe", c.StartupProbe)
}

func hostSideProbe(path string, probe *corev1.Probe) *admissionError {
	if probe == nil {
		return nil
	}
	var kind string
	switch {
	case probe.HTTPGet != nil:
		kind = "httpGet"
	case probe.TCPSocket != nil:
		kind = "tcpSocket"
	case probe.GRPC != nil:
		kind = "grpc"
	default:
		return nil
	}
	return &admissionError{
		Reason:  ReasonHostProbeUnsupported,
		Message: fmt.Sprintf("%s.%s is a host-side probe; only exec probes are supported", path, kind),
	}
}

// SetAdmissionMetrics records CreatePod rejections on m. A nil metrics
// value leaves counting off, which existing tests rely on.
func (p *Provider) SetAdmissionMetrics(m admissionMetrics) {
	if p == nil {
		return
	}
	p.admitMetrics = m
}

func (p *Provider) noteAdmissionRejection(reason string) {
	if p == nil || p.admitMetrics == nil {
		return
	}
	p.admitMetrics.NoteAdmissionRejection(reason)
}
