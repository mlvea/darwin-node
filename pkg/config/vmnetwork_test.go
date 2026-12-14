package config

import (
	"strings"
	"testing"
)

func TestVMNetworkUserspaceRequiresSupervisor(t *testing.T) {
	v := VMNetwork{Mode: "USERSPACE"}
	agent := DefaultSupervisor()
	if err := v.Validate(agent); err == nil {
		t.Fatal("agent without supervisors accepted userspace")
	}
	on := agent
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	if err := v.Validate(on); err != nil {
		t.Fatal(err)
	}
	sup := agent
	sup.Role = RoleSupervisor
	sup.Slot = 0
	sup.RunDir = t.TempDir()
	if err := v.Validate(sup); err != nil {
		t.Fatal(err)
	}
	bad := VMNetwork{Mode: "bridge"}
	if err := bad.Validate(on); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestVMNetworkEnv(t *testing.T) {
	t.Setenv("DARWIN_NODE_VM_NETWORK", "nat")
	t.Setenv("DARWIN_NODE_VM_NET_MTU", "9000")
	v := DefaultVMNetwork()
	if !v.Userspace() || v.MTU != DefaultNetMTU {
		t.Fatalf("default %+v", v)
	}
	if err := v.MergeEnv(); err != nil {
		t.Fatal(err)
	}
	if !v.NAT() || v.MTU != 9000 {
		t.Fatalf("mode %+v", v)
	}
}

func TestVMNetworkMTUEnvRejectsGarbage(t *testing.T) {
	t.Setenv("DARWIN_NODE_VM_NET_MTU", "big")
	v := DefaultVMNetwork()
	if err := v.MergeEnv(); err == nil || !strings.Contains(err.Error(), "DARWIN_NODE_VM_NET_MTU") {
		t.Fatalf("err %v", err)
	}
}
