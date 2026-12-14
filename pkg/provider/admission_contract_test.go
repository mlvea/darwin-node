package provider

import (
	"testing"

	"github.com/mlvea/darwin-node/pkg/observability"
	"github.com/mlvea/darwin-node/pkg/sidecar"

	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func contractPod(name string) *corev1.Pod {
	pod := testPod(name, corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever,
		Containers:    []corev1.Container{macosContainer("100m", "256Mi", "1")},
	})
	return pod
}

func withOwner(pod *corev1.Pod, apiVersion, kind string) *corev1.Pod {
	pod.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: apiVersion,
		Kind:       kind,
		Name:       "parent",
		UID:        "parent-uid",
	}}
	return pod
}

func TestRunContractRejectsRestartPolicy(t *testing.T) {
	env := newAdmitEnv(t, sidecar.None{})
	for _, policy := range []corev1.RestartPolicy{"", corev1.RestartPolicyAlways, corev1.RestartPolicyOnFailure} {
		pod := contractPod("pol-" + string(policy))
		if policy == "" {
			pod.Name = "pol-empty"
			pod.UID = "uid-pol-empty"
		}
		pod.Spec.RestartPolicy = policy
		assertRejected(t, env, pod, ReasonRestartPolicyNotNever)
	}
}

func TestRunContractAllowsRunToCompletionOwners(t *testing.T) {
	owners := []struct {
		name, apiVersion, kind string
	}{
		{"bare", "", ""},
		{"job", "batch/v1", "Job"},
		{"workflow", "argoproj.io/v1alpha1", "Workflow"},
		{"taskrun", "tekton.dev/v1", "TaskRun"},
		{"taskrun-beta", "tekton.dev/v1beta1", "TaskRun"},
		{"runner", "actions.github.com/v1alpha1", "EphemeralRunner"},
	}
	for _, tc := range owners {
		t.Run(tc.name, func(t *testing.T) {
			pod := contractPod(tc.name)
			if tc.kind != "" {
				withOwner(pod, tc.apiVersion, tc.kind)
			}
			if err := decideRunContract(pod); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRunContractRejectsControllerOwners(t *testing.T) {
	env := newAdmitEnv(t, sidecar.None{})
	cases := []struct {
		name, apiVersion, kind string
	}{
		{"deploy", "apps/v1", "Deployment"},
		{"rs", "apps/v1", "ReplicaSet"},
		{"sts", "apps/v1", "StatefulSet"},
		{"ds", "apps/v1", "DaemonSet"},
		{"cron", "batch/v1", "CronJob"},
		{"job-wrong-group", "apps/v1", "Job"},
		{"workflow-wrong-group", "example.com/v1", "Workflow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := withOwner(contractPod(tc.name), tc.apiVersion, tc.kind)
			assertRejected(t, env, pod, ReasonDisallowedOwner)
		})
	}
}

func TestRunContractRejectsSidecarsInitAndEphemeral(t *testing.T) {
	env := newAdmitEnv(t, sidecar.None{})
	side := contractPod("side")
	side.Spec.Containers = append(side.Spec.Containers, corev1.Container{Name: "log", Image: "busybox:1.36"})
	assertRejected(t, env, side, ReasonSidecarUnsupported)

	init := contractPod("init")
	init.Spec.InitContainers = []corev1.Container{{Name: "setup", Image: "busybox:1.36"}}
	assertRejected(t, env, init, ReasonSidecarUnsupported)

	eph := contractPod("eph")
	eph.Spec.EphemeralContainers = []corev1.EphemeralContainer{{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug", Image: "busybox:1.36"},
	}}
	assertRejected(t, env, eph, ReasonSidecarUnsupported)
}

func TestRunContractRejectsReadinessHostPortAndHostProbes(t *testing.T) {
	env := newAdmitEnv(t, sidecar.None{})

	ready := contractPod("ready")
	ready.Spec.Containers[0].ReadinessProbe = &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}},
	}
	assertRejected(t, env, ready, ReasonReadinessProbeUnsupported)

	hp := contractPod("hp")
	hp.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 80, HostPort: 8080}}
	assertRejected(t, env, hp, ReasonHostPortUnsupported)

	for _, tc := range []struct {
		name    string
		handler corev1.ProbeHandler
	}{
		{"http", corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Port: intstr.FromInt(80)}}},
		{"tcp", corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt(80)}}},
		{"grpc", corev1.ProbeHandler{GRPC: &corev1.GRPCAction{Port: 80}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := contractPod("probe-" + tc.name)
			pod.Spec.Containers[0].LivenessProbe = &corev1.Probe{ProbeHandler: tc.handler}
			assertRejected(t, env, pod, ReasonHostProbeUnsupported)
		})
	}

	execPod := contractPod("exec")
	execPod.Spec.Containers[0].LivenessProbe = &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}},
	}
	execPod.Spec.Containers[0].StartupProbe = &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}},
	}
	if err := decideRunContract(execPod); err != nil {
		t.Fatal(err)
	}
}

func TestRunContractCountsRejections(t *testing.T) {
	env := newAdmitEnv(t, sidecar.None{})
	m := observability.NewMetrics()
	env.p.SetAdmissionMetrics(m)
	pod := contractPod("metric")
	pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
	assertRejected(t, env, pod, ReasonRestartPolicyNotNever)
	if got := admissionCounter(t, m, ReasonRestartPolicyNotNever); got != 1 {
		t.Fatalf("darwin_node_admission_rejections_total{reason=%s}=%v, want 1", ReasonRestartPolicyNotNever, got)
	}
}

func admissionCounter(t *testing.T, m *observability.Metrics, reason string) float64 {
	t.Helper()
	families, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range families {
		if fam.GetName() != "darwin_node_admission_rejections_total" {
			continue
		}
		for _, metric := range fam.GetMetric() {
			if labelValue(metric, "reason") == reason {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func labelValue(metric *dto.Metric, name string) string {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}
