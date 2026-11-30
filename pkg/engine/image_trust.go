package engine

import (
	"context"
	"errors"
	"strings"

	"github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/image"
	"github.com/mlvea/darwin-node/pkg/imagepolicy"
)

// configureImagePolicy loads the trust policy onto the puller. An empty
// path leaves Policy nil, which allows every image. A path that cannot
// be loaded denies every image: New does not return an error, and a
// caller that skipped Validate must not fall open.
func configureImagePolicy(m *image.Manager, cfg config.Config) {
	path := strings.TrimSpace(cfg.ImagePolicyPath)
	if path == "" || m == nil {
		return
	}
	policy, err := imagepolicy.Load(path)
	if err != nil {
		m.Policy = imagepolicy.DenyAll(err)
		return
	}
	m.Policy = policy
}

// imageTrustChecker re-checks a committed cache against the current
// policy. *image.Manager implements it. A test puller that does not is
// left alone unless a policy file is configured, in which case the cache
// is refused.
type imageTrustChecker interface {
	VerifyCached(ctx context.Context, ref string, creds image.RegistryCreds, dir string) error
}

func (e *Engine) verifyCachedImage(ctx context.Context, ref string, creds image.RegistryCreds, dir string) error {
	if e.puller == nil {
		return e.policyWithoutPuller()
	}
	checker, ok := e.puller.(imageTrustChecker)
	if !ok {
		if strings.TrimSpace(e.cfg.ImagePolicyPath) != "" {
			return imagepolicy.Denied("image policy is set but the puller cannot verify cached images")
		}
		return nil
	}
	return checker.VerifyCached(ctx, ref, creds, dir)
}

func (e *Engine) unconfiguredPull(ref string) (image.LocalImage, error) {
	if err := e.policyWithoutPuller(); err != nil {
		return image.LocalImage{}, err
	}
	return image.LoadCommitted(image.CacheDir(e.cfg.CacheDir, ref))
}

func (e *Engine) policyWithoutPuller() error {
	if strings.TrimSpace(e.cfg.ImagePolicyPath) == "" {
		return nil
	}
	return imagepolicy.Denied("image policy is set but image pull is not configured")
}

type podReason interface {
	PodReason() string
}

// failImagePull records a terminal image-trust failure on the pod. The
// warning uses the policy reason. failWith still emits the usual Failed
// warning so other failure paths keep their event.
func (e *Engine) failImagePull(rec *podRecord, err error) {
	reason := "Failed"
	var pr podReason
	if errors.As(err, &pr) {
		if got := pr.PodReason(); got != "" {
			reason = got
		}
	}
	if reason != "" && reason != "Failed" {
		e.events.Warn(context.Background(), reason, guest.SanitizeGuestText(err.Error()))
	}
	e.failWith(rec, reason, err)
}
