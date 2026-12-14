package engine

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/runtime/simvz"
	"github.com/mlvea/darwin-node/pkg/types"

	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

type finFunc func(ctx context.Context, namespace, name, uid string) error

func (f finFunc) FinalizePod(ctx context.Context, namespace, name, uid string) error {
	return f(ctx, namespace, name, uid)
}

func TestSimVZFastFinalizeAfterStop(t *testing.T) {
	bin, err := simvz.GuestAgentBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	leaks := goleak.IgnoreCurrent()
	before := simFDBefore(t)
	e, rt := simEngine(t, simvz.Options{GuestBinary: bin})
	pod := samplePod("fin", "uid-fin")
	cs := k8sfake.NewSimpleClientset(pod)
	var got []metav1.DeleteOptions
	cs.PrependReactor("delete", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		del, ok := action.(clienttesting.DeleteAction)
		if !ok {
			return true, nil, fmt.Errorf("not a delete")
		}
		opts := del.GetDeleteOptions()
		got = append(got, opts)
		if opts.Preconditions == nil || opts.Preconditions.UID == nil {
			return true, nil, fmt.Errorf("missing uid precondition")
		}
		obj, err := cs.Tracker().Get(podsResource(), del.GetNamespace(), del.GetName())
		if err != nil {
			return true, nil, err
		}
		live, ok := obj.(*corev1.Pod)
		if !ok {
			return true, nil, fmt.Errorf("%T", obj)
		}
		if live.UID != *opts.Preconditions.UID {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, del.GetName(), fmt.Errorf("uid precondition"))
		}
		return false, nil, nil
	})
	runningAt := -1
	api := NewAPIPodFinalizer(cs)
	e.SetPodFinalizer(finFunc(func(ctx context.Context, namespace, name, uid string) error {
		runningAt = rt.Running()
		return api.FinalizePod(ctx, namespace, name, uid)
	}))
	defer finishSimPod(t, e, "fin", before, leaks)
	if err := e.Create(context.Background(), pod, Credentials{}); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, e, "default", "fin", corev1.PodRunning)
	if err := e.Delete(context.Background(), "default", "fin", 0); err != nil {
		t.Fatal(err)
	}
	if runningAt != 0 {
		t.Fatalf("finalizer saw %d running VMs", runningAt)
	}
	if len(got) != 1 || got[0].GracePeriodSeconds == nil || *got[0].GracePeriodSeconds != 0 {
		t.Fatalf("delete options %+v", got)
	}
	if got[0].Preconditions == nil || got[0].Preconditions.UID == nil || *got[0].Preconditions.UID != "uid-fin" {
		t.Fatalf("preconditions %+v", got[0].Preconditions)
	}
	if _, err := cs.CoreV1().Pods("default").Get(context.Background(), "fin", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("pod still present: %v", err)
	}
	recreated := samplePod("fin", "uid-new")
	if _, err := cs.CoreV1().Pods("default").Create(context.Background(), recreated, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := api.FinalizePod(context.Background(), "default", "fin", "uid-fin"); err != nil {
		t.Fatal(err)
	}
	live, err := cs.CoreV1().Pods("default").Get(context.Background(), "fin", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if live.UID != "uid-new" {
		t.Fatalf("recreated pod uid %s", live.UID)
	}
}

func TestFastFinalizeSkipsVMThatDidNotStop(t *testing.T) {
	e := testEngine(t)
	called := false
	e.SetPodFinalizer(finFunc(func(context.Context, string, string, string) error {
		called = true
		return nil
	}))
	pod := samplePod("stuck", "uid-stuck")
	e.mu.Lock()
	e.pods[Key("default", "stuck")] = &podRecord{
		pod:     pod,
		machine: &stuckMachine{},
		phase:   corev1.PodRunning,
	}
	e.mu.Unlock()
	if err := e.Delete(context.Background(), "default", "stuck", 0); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("finalized a VM that did not reach Stopped")
	}
}

type stuckMachine struct{}

func (stuckMachine) ID() types.MachineID { return types.MachineID{Name: "stuck"} }
func (stuckMachine) Start(context.Context) error {
	return nil
}
func (stuckMachine) Stop(context.Context, time.Duration) error { return fmt.Errorf("stop failed") }
func (stuckMachine) Status() types.VMStatus {
	return types.VMStatus{State: types.VMRunning}
}
func (stuckMachine) DialAgent(context.Context) (*guest.Client, error) { return nil, nil }
func (stuckMachine) Logs() io.ReadCloser                              { return nil }

func podsResource() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}
}
