package volume

import (
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestMaterializeRejectsSymlinkedVolumeRoot(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "volumes")
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
	_, _, err := Materialize(configMapRequest(root, "pwned"))
	if err == nil {
		t.Fatal("materialize followed a symlink volume root")
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "cfg")); statErr == nil {
		t.Fatal("wrote the volume into the symlink target")
	}
}

func TestMaterializeRejectsSymlinkedEmptyDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ed")); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", UID: "uid"},
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "ed", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
			Containers: []corev1.Container{{
				Name:         "macos",
				VolumeMounts: []corev1.VolumeMount{{Name: "ed", MountPath: "/data"}},
			}},
		},
	}
	_, _, err := Materialize(Request{Pod: pod, Container: pod.Spec.Containers[0], RootDir: root})
	if err == nil {
		t.Fatal("emptyDir followed a directory symlink")
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
}

func TestSubPathRejectsRelativeSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "real", "file")
	if err := os.WriteFile(file, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := volumeSubPath(root, "link"); err == nil {
		t.Fatal("relative symlink subPath was followed")
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, err)
	}
}
