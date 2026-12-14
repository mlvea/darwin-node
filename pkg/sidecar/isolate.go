package sidecar

import (
	"fmt"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// ValidatePodIsolation rejects host namespaces. They apply to every
// container in the pod, including a sidecar, and there is no safe way to
// honour them on the host Docker daemon.
func ValidatePodIsolation(pod *corev1.Pod) error {
	if pod == nil {
		return fmt.Errorf("nil pod")
	}
	if pod.Spec.HostNetwork {
		return fmt.Errorf("hostNetwork is not supported")
	}
	if pod.Spec.HostPID {
		return fmt.Errorf("hostPID is not supported")
	}
	if pod.Spec.HostIPC {
		return fmt.Errorf("hostIPC is not supported")
	}
	return nil
}

// ValidateContainerIsolation rejects a sidecar that would run with host
// privileges. The VM container is not passed here. runAsNonRoot requires an
// explicit non-zero runAsUser: the image USER is not inspected.
func ValidateContainerIsolation(pod *corev1.Pod, c corev1.Container) error {
	if err := ValidatePodIsolation(pod); err != nil {
		return err
	}
	sc := c.SecurityContext
	if sc != nil {
		if sc.Privileged != nil && *sc.Privileged {
			return fmt.Errorf("sidecar %q: privileged is not supported", c.Name)
		}
		if sc.AllowPrivilegeEscalation != nil && *sc.AllowPrivilegeEscalation {
			return fmt.Errorf("sidecar %q: allowPrivilegeEscalation is not supported", c.Name)
		}
		if sc.Capabilities != nil && len(sc.Capabilities.Add) > 0 {
			return fmt.Errorf("sidecar %q: adding capabilities is not supported", c.Name)
		}
		if sc.RunAsUser != nil && *sc.RunAsUser < 0 {
			return fmt.Errorf("sidecar %q: runAsUser must be >= 0", c.Name)
		}
		if sc.RunAsGroup != nil && *sc.RunAsGroup < 0 {
			return fmt.Errorf("sidecar %q: runAsGroup must be >= 0", c.Name)
		}
	}
	uid, _, nonRoot := mergedIdentity(pod, c)
	if nonRoot && (uid == nil || *uid == 0) {
		return fmt.Errorf("sidecar %q: runAsNonRoot requires an explicit non-zero runAsUser", c.Name)
	}
	for _, m := range c.VolumeMounts {
		if isDockerSock(m.MountPath) {
			return fmt.Errorf("sidecar %q: docker.sock mounts are not supported", c.Name)
		}
		src := volumeSource(pod, m.Name)
		if src != nil && src.HostPath != nil && isDockerSock(src.HostPath.Path) {
			return fmt.Errorf("sidecar %q: docker.sock mounts are not supported", c.Name)
		}
	}
	return nil
}

func isDockerSock(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	return strings.EqualFold(filepath.Base(filepath.Clean(path)), "docker.sock")
}

func volumeSource(pod *corev1.Pod, name string) *corev1.VolumeSource {
	if pod == nil {
		return nil
	}
	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == name {
			return &pod.Spec.Volumes[i].VolumeSource
		}
	}
	return nil
}

func mergedIdentity(pod *corev1.Pod, c corev1.Container) (uid, gid *int64, nonRoot bool) {
	if pod != nil && pod.Spec.SecurityContext != nil {
		psc := pod.Spec.SecurityContext
		uid, gid = psc.RunAsUser, psc.RunAsGroup
		if psc.RunAsNonRoot != nil {
			nonRoot = *psc.RunAsNonRoot
		}
	}
	if c.SecurityContext != nil {
		sc := c.SecurityContext
		if sc.RunAsUser != nil {
			uid = sc.RunAsUser
		}
		if sc.RunAsGroup != nil {
			gid = sc.RunAsGroup
		}
		if sc.RunAsNonRoot != nil {
			nonRoot = *sc.RunAsNonRoot
		}
	}
	return uid, gid, nonRoot
}
