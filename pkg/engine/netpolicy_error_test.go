package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/mlvea/darwin-node/pkg/supervisor"
)

func TestNetPolicyRejectionIsPermanentAndTransportIsNot(t *testing.T) {
	if !isPermanentStartError(fmt.Errorf("wrap: %w", supervisor.ErrNetPolicy)) {
		t.Fatal("snapshot rejection must fail the pod once")
	}
	if !isPermanentStartError(supervisor.ErrNetPolicyUnsupported) {
		t.Fatal("missing capability must fail the pod once")
	}
	if reason, ok := netPolicyPodReason(supervisor.ErrNetPolicy); !ok || reason != ReasonUserspaceNetPolicyRejected {
		t.Fatalf("pod reason %q ok %v", reason, ok)
	}
	if netPolicyEventReason(ReasonUserspaceNetPolicyRejected) != ReasonUserspaceNetPolicyRejected {
		t.Fatal("rejection event reason")
	}
	for _, err := range []error{
		io.EOF,
		io.ErrUnexpectedEOF,
		context.DeadlineExceeded,
		errors.New("netpolicy: no control connection"),
		errors.New("dial unix: connection refused"),
	} {
		if isPermanentStartError(err) {
			t.Fatalf("%v was permanent", err)
		}
		if _, ok := netPolicyPodReason(err); ok {
			t.Fatalf("%v was given a netpolicy pod reason", err)
		}
	}
}
