package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
)

func TestVMNetworkDefaultsUserspaceRequiresSupervisor(t *testing.T) {
	clearSupervisorEnv(t)
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		t.Fatal("starter ran")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--vm-network=userspace requires --vm-supervisor=on") {
		t.Fatalf("err %v", err)
	}
}

func TestVMNetworkUserspaceWithSupervisor(t *testing.T) {
	clearSupervisorEnv(t)
	t.Setenv("DARWIN_NODE_VM_SUPERVISOR_RUN_DIR", t.TempDir())
	var got dnconfig.VMNetwork
	cmd, _, _, err := buildCommand(func(ctx context.Context, _ dnconfig.Config, _ bool, _ *shutdownGate) error {
		got = dnconfig.VMNetworkFrom(ctx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--vm-supervisor=on", "--vm-net-mtu=2000"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !got.Userspace() || got.MTU != 2000 {
		t.Fatalf("mode %+v", got)
	}
}

func TestVMNetworkJumboMTUGate(t *testing.T) {
	clearSupervisorEnv(t)
	t.Setenv("DARWIN_NODE_VM_SUPERVISOR_RUN_DIR", t.TempDir())
	var got dnconfig.VMNetwork
	cmd, _, _, err := buildCommand(func(ctx context.Context, _ dnconfig.Config, _ bool, _ *shutdownGate) error {
		got = dnconfig.VMNetworkFrom(ctx)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--vm-supervisor=on", "--vm-net-mtu=9000"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err = cmd.Execute()
	if err != nil {
		if !strings.Contains(err.Error(), "net.local.dgram.maxdgram") {
			t.Fatal(err)
		}
		return
	}
	if got.MTU != 9000 {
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

func TestNATDeprecationWarnsOncePerCall(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		netMTUMu.Lock()
		netMTU = 0
		netMTUMu.Unlock()
	})
	noteVMNetworkStartup(dnconfig.VMNetwork{Mode: dnconfig.VMNetworkNAT, MTU: dnconfig.DefaultNetMTU})
	text := buf.String()
	if !strings.Contains(text, "deprecated") || !strings.Contains(text, event.ReasonVMNetworkNATDeprecated) {
		t.Fatalf("log %q", text)
	}
	buf.Reset()
	noteVMNetworkStartup(dnconfig.VMNetwork{Mode: dnconfig.VMNetworkUserspace, MTU: 2000})
	if buf.Len() != 0 {
		t.Fatalf("userspace logged %q", buf.String())
	}
	if startupNetMTU() != 2000 {
		t.Fatalf("mtu %d", startupNetMTU())
	}
}
