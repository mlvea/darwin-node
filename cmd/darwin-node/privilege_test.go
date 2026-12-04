package main

import (
	"context"
	"io"
	"strings"
	"testing"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
)

func TestAllowRootFlagDefaultsFalse(t *testing.T) {
	clearSupervisorEnv(t)
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := cmd.Flags().Lookup("allow-root")
	if f == nil {
		t.Fatal("missing --allow-root")
	}
	if f.DefValue != "false" {
		t.Fatalf("default %q", f.DefValue)
	}
}

func TestRootStartIsRefused(t *testing.T) {
	clearSupervisorEnv(t)
	orig := euid
	t.Cleanup(func() { euid = orig })
	euid = func() int { return 0 }
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		t.Fatal("agent started as root")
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
	if err == nil || !strings.Contains(err.Error(), "refusing to start as root") {
		t.Fatalf("err %v", err)
	}
}

func TestAllowRootStartsAsRoot(t *testing.T) {
	clearSupervisorEnv(t)
	orig := euid
	t.Cleanup(func() { euid = orig })
	euid = func() int { return 0 }
	started := false
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		started = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--allow-root"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !started {
		t.Fatal("break-glass root start did not run")
	}
}

func TestNonRootStarts(t *testing.T) {
	clearSupervisorEnv(t)
	orig := euid
	t.Cleanup(func() { euid = orig })
	euid = func() int { return 450 }
	started := false
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		started = true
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
	if !started {
		t.Fatal("unprivileged start did not run")
	}
}

func TestSupervisorRoleRefusesRoot(t *testing.T) {
	clearSupervisorEnv(t)
	t.Setenv("DARWIN_NODE_VM_SUPERVISOR_RUN_DIR", t.TempDir())
	orig := euid
	t.Cleanup(func() { euid = orig })
	euid = func() int { return 0 }
	cmd, _, _, err := buildCommand(func(context.Context, dnconfig.Config, bool, *shutdownGate) error {
		t.Fatal("supervisor role started as root")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"--role=supervisor", "--slot=0"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "refusing to start as root") {
		t.Fatalf("err %v", err)
	}
}
