package engine

import (
	"context"

	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/types"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// PodFinalizer removes the API object for a pod whose VM has stopped.
type PodFinalizer interface {
	FinalizePod(ctx context.Context, namespace, name, uid string) error
}

// SetPodFinalizer installs the API delete used after a confirmed stop.
// A nil finalizer leaves the pod object to the caller.
func (e *Engine) SetPodFinalizer(f PodFinalizer) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.finalizer = f
	e.mu.Unlock()
}

func (e *Engine) podFinalizer() PodFinalizer {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.finalizer
}

func vmStopped(m runtime.Machine) bool {
	if m == nil {
		return false
	}
	return m.Status().State == types.VMStopped
}

func (e *Engine) fastFinalize(ctx context.Context, namespace, name, uid string) {
	fin := e.podFinalizer()
	if fin == nil || namespace == "" || name == "" || uid == "" {
		return
	}
	if err := fin.FinalizePod(ctx, namespace, name, uid); err != nil {
		e.events.Warn(ctx, event.ReasonPodFinalizeFailed, err.Error())
	}
}

type apiPodFinalizer struct {
	client kubernetes.Interface
}

// NewAPIPodFinalizer deletes the pod with grace 0 and a UID precondition.
func NewAPIPodFinalizer(client kubernetes.Interface) PodFinalizer {
	return apiPodFinalizer{client: client}
}

func (f apiPodFinalizer) FinalizePod(ctx context.Context, namespace, name, uid string) error {
	if f.client == nil || namespace == "" || name == "" || uid == "" {
		return nil
	}
	grace := int64(0)
	u := k8stypes.UID(uid)
	err := f.client.CoreV1().Pods(namespace).Delete(ctx, name, metav1.DeleteOptions{
		GracePeriodSeconds: &grace,
		Preconditions:      &metav1.Preconditions{UID: &u},
	})
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		return nil
	}
	return err
}
