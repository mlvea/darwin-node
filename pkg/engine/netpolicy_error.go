package engine

import (
	"errors"

	"github.com/mlvea/darwin-node/pkg/event"
	"github.com/mlvea/darwin-node/pkg/supervisor"
)

// ReasonUserspaceNetPolicyRejected is the pod and event reason when the
// supervisor refuses a NetPolicySnapshot. A missing capability uses
// event.ReasonUserspaceNetPolicyUnsupported instead. A dropped control
// connection is not this reason: that start is retried.
const ReasonUserspaceNetPolicyRejected = "UserspaceNetPolicyRejected"

// permanentNetPolicyStart is true for a snapshot the supervisor will
// reject again. Transport failures are not permanent.
func permanentNetPolicyStart(err error) bool {
	return errors.Is(err, supervisor.ErrNetPolicy) || errors.Is(err, supervisor.ErrNetPolicyUnsupported)
}

func netPolicyPodReason(err error) (string, bool) {
	switch {
	case errors.Is(err, supervisor.ErrNetPolicyUnsupported):
		return event.ReasonUserspaceNetPolicyUnsupported, true
	case errors.Is(err, supervisor.ErrNetPolicy):
		return ReasonUserspaceNetPolicyRejected, true
	default:
		return "", false
	}
}

func netPolicyEventReason(reason string) string {
	switch reason {
	case event.ReasonUserspaceNetPolicyUnsupported, ReasonUserspaceNetPolicyRejected:
		return reason
	default:
		return event.ReasonFailed
	}
}
