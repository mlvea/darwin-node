package imagepolicy

import "fmt"

// Pod status reasons. A signature that was fetched and does not verify,
// or a digest with no signature, is ImageSignatureInvalid. A rule that
// refuses the reference without consulting a signature is
// ImagePolicyDenied. Both are terminal for that digest: the engine must
// not retry them and must not take a VM slot.
const (
	ReasonInvalid = "ImageSignatureInvalid"
	ReasonDenied  = "ImagePolicyDenied"
)

// Error is a terminal image-trust failure. Retryable registry errors are
// ordinary errors and do not use this type.
type Error struct {
	Reason string
	Msg    string
}

func (e *Error) Error() string {
	if e == nil || e.Msg == "" {
		return "image policy error"
	}
	return e.Msg
}

// Permanent tells the engine not to back off and try the same digest again.
func (e *Error) Permanent() bool { return e != nil }

// PodReason is the pod status reason and the warning event reason.
func (e *Error) PodReason() string {
	if e == nil || e.Reason == "" {
		return ReasonInvalid
	}
	return e.Reason
}

// Denied is a policy rejection that is not a bad signature.
func Denied(format string, args ...any) error {
	return &Error{Reason: ReasonDenied, Msg: fmt.Sprintf(format, args...)}
}

// Invalid is a missing or bad signature for a digest the policy requires.
func Invalid(format string, args ...any) error {
	return &Error{Reason: ReasonInvalid, Msg: fmt.Sprintf(format, args...)}
}
