package main

import (
	"context"
	"errors"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestProbeNetPolicyRBACForbiddenSkipsCompiler(t *testing.T) {
	client := k8sfake.NewSimpleClientset()
	client.PrependReactor("list", "services", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "", Resource: "services"}, "", errors.New("no"))
	})
	ctx := dnconfig.WithVMNetwork(context.Background(), dnconfig.VMNetwork{Mode: dnconfig.VMNetworkUserspace})
	if err := probeNetPolicyRBAC(ctx, client); !apierrors.IsForbidden(err) {
		t.Fatalf("probe: %v", err)
	}
	stop := startNetPolicy(ctx, dnconfig.Config{NodeName: "n"}, client, nil)
	stop()
}

func TestStartNetPolicyNATDoesNotProbe(t *testing.T) {
	ctx := dnconfig.WithVMNetwork(context.Background(), dnconfig.VMNetwork{Mode: dnconfig.VMNetworkNAT})
	stop := startNetPolicy(ctx, dnconfig.Config{}, nil, nil)
	stop()
}
