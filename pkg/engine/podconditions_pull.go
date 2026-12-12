package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/mlvea/darwin-node/pkg/image"
	"github.com/mlvea/darwin-node/pkg/imagepolicy"
)

// imagePullMaxAttempts is the pull budget. Auth failures and other
// permanent errors stop on the first attempt. A transient registry error
// is retried until this many attempts have failed, then the pod is Failed
// with reason ImagePullFailure and the scheduler's vm-slot is released.
// Boot and guest-agent dial are not capped.
const imagePullMaxAttempts = 5

// imagePullExhausted is the error returned when the pull budget is spent.
// It is permanent so retryTransient does not sleep again, and it carries
// the pod reason the API object should show.
type imagePullExhausted struct{ err error }

func (e imagePullExhausted) Error() string {
	if e.err == nil {
		return "image pull retries exhausted"
	}
	return "image pull retries exhausted: " + e.err.Error()
}

func (e imagePullExhausted) Unwrap() error { return e.err }

func (imagePullExhausted) Permanent() bool { return true }

func (imagePullExhausted) PodReason() string { return reasonImagePullFailure }

// retryImagePull runs fn with the shared start backoff and stops after
// imagePullMaxAttempts transient failures. Permanent errors, including
// auth, an invalid signature, and a size limit, return immediately.
func (e *Engine) retryImagePull(ctx context.Context, rec *podRecord, fn func() error) error {
	attempts := 0
	return e.retryTransient(ctx, rec, "image pull", func() error {
		attempts++
		err := fn()
		if err == nil || ctx.Err() != nil || isPermanentStartError(err) || attempts < imagePullMaxAttempts {
			return err
		}
		return imagePullExhausted{err: err}
	})
}

// imagePullPodReason is the pod status reason for a terminal pull.
// Signature and policy errors keep their own reasons. Auth, and a pull
// that used up its attempts, are ImagePullFailure. A size or cycle limit
// stays Failed.
func imagePullPodReason(err error) string {
	if err == nil {
		return "Failed"
	}
	var pr podReason
	if errors.As(err, &pr) {
		if got := pr.PodReason(); got != "" {
			return got
		}
	}
	if imagePullAuth(err) {
		return reasonImagePullFailure
	}
	return "Failed"
}

func imagePullAuth(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "authentication required") ||
		strings.Contains(msg, "auth denied") ||
		strings.Contains(msg, "forbidden")
}

func imageTerminalReason(reason string) bool {
	switch reason {
	case reasonImagePullFailure, imagepolicy.ReasonInvalid, imagepolicy.ReasonDenied:
		return true
	default:
		return false
	}
}

// finishImagePull records whether the pull that just returned was a
// committed-cache hit or a fetch. script pullers do not go through the
// image manager, so a missing lookup is a fetch. A host directory is a
// cache hit. hit_warm is recorded by the warm-adopt path, not here.
func (e *Engine) finishImagePull(uid, ref string) {
	kind := pullFetched
	switch image.LastCacheLookup(ref) {
	case image.CacheHitSnapshot, image.CacheHitWarm:
		kind = pullCache
	}
	if hostImagePath(ref) {
		kind = pullCache
	}
	e.setPullKind(uid, kind)
}
