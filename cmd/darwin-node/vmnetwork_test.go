package main

import (
	"context"
	"io"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
)

func TestVMNetworkDefaultsNAT(t *testing.T) {
	clearSupervisorEnv(t)
	var got dnconfig.VMNetwork
	cmd, _, _, err := buildCommand(func(ctx context.Context, _ dnconfig.Config, _ bool, _ *shutdownGate) error {
		got = dnconfig.VMNetworkFrom(ctx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got.Userspace() || got.Mode != dnconfig.VMNetworkNAT {
		t.Fatalf("mode %+v", got)
	}
}

func TestVMNetworkFlagBeatsEnv(t *testing.T) {
	clearSupervisorEnv(t)
	t.Setenv("DARWIN_NODE_VM_NETWORK", "userspace")
	t.Setenv("DARWIN_NODE_VM_SUPERVISOR", "on")
	t.Setenv("DARWIN_NODE_VM_SUPERVISOR_RUN_DIR", t.TempDir())
	var got dnconfig.VMNetwork
	cmd, _, _, err := buildCommand(func(ctx context.Context, _ dnconfig.Config, _ bool, _ *shutdownGate) error {
		got = dnconfig.VMNetworkFrom(ctx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--vm-network=nat", "--vm-supervisor=on"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got.Userspace() {
		t.Fatal("explicit --vm-network=nat lost to the environment")
	}
}

func TestVMNetworkUserspaceRequiresSupervisorFlag(t *testing.T) {
	clearSupervisorEnv(t)
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		t.Fatal("starter ran")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--vm-network=userspace"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err == nil {
		t.Fatal("userspace without --vm-supervisor=on was accepted")
	}
}
