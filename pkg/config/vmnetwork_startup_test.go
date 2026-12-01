package config

import (
	"strings"
	"testing"
)

func TestCheckStartupUserspaceRequiresSupervisor(t *testing.T) {
	v := VMNetwork{Mode: "userspace"}
	err := CheckStartup(&v, DefaultSupervisor())
	if err == nil || !strings.Contains(err.Error(), "--vm-network=userspace requires --vm-supervisor=on") {
		t.Fatalf("err %v", err)
	}
	on := DefaultSupervisor()
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	if err := CheckStartup(&v, on); err != nil {
		t.Fatal(err)
	}
	sup := DefaultSupervisor()
	sup.Role = RoleSupervisor
	sup.Slot = 0
	sup.RunDir = t.TempDir()
	again := VMNetwork{Mode: "USERSPACE"}
	if err := CheckStartup(&again, sup); err != nil {
		t.Fatal(err)
	}
	nat := DefaultVMNetwork()
	if err := CheckStartup(&nat, DefaultSupervisor()); err != nil {
		t.Fatal(err)
	}
	bad := VMNetwork{Mode: "bridge"}
	if err := CheckStartup(&bad, on); err == nil {
		t.Fatal("unknown mode accepted")
	}
	if err := CheckStartup(nil, on); err == nil {
		t.Fatal("nil network accepted")
	}
}
