package config

import (
	"runtime"
	"strings"
	"testing"
)

func TestCheckStartupUserspaceRequiresSupervisor(t *testing.T) {
	v := VMNetwork{Mode: "userspace"}
	err := CheckStartup(&v, DefaultSupervisor())
	if err == nil || !strings.Contains(err.Error(), "--vm-network=userspace requires --vm-supervisor=on") {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(err.Error(), "--vm-network=nat") {
		t.Fatalf("error does not name the deprecated flag: %v", err)
	}
	on := DefaultSupervisor()
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	if err := CheckStartup(&v, on); err != nil {
		t.Fatal(err)
	}
	if v.Mode != VMNetworkUserspace || v.MTU != DefaultNetMTU {
		t.Fatalf("normalized %+v", v)
	}
	sup := DefaultSupervisor()
	sup.Role = RoleSupervisor
	sup.Slot = 0
	sup.RunDir = t.TempDir()
	again := VMNetwork{Mode: "USERSPACE"}
	if err := CheckStartup(&again, sup); err != nil {
		t.Fatal(err)
	}
	// The default is userspace, so a bare agent fails closed.
	def := DefaultVMNetwork()
	if err := CheckStartup(&def, DefaultSupervisor()); err == nil {
		t.Fatal("default userspace without a supervisor was accepted")
	}
	nat := VMNetwork{Mode: VMNetworkNAT}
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

func TestCheckStartupMTURange(t *testing.T) {
	on := DefaultSupervisor()
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	low := VMNetwork{Mode: VMNetworkUserspace, MTU: 1499}
	if err := CheckStartup(&low, on); err == nil || !strings.Contains(err.Error(), "--vm-net-mtu") {
		t.Fatalf("err %v", err)
	}
	high := VMNetwork{Mode: VMNetworkNAT, MTU: MaxNetMTU + 1}
	if err := CheckStartup(&high, on); err == nil {
		t.Fatal("mtu above 32768 accepted")
	}
	top := VMNetwork{Mode: VMNetworkNAT, MTU: MaxNetMTU}
	if err := CheckStartup(&top, DefaultSupervisor()); err != nil {
		t.Fatal(err)
	}
}

func TestCheckStartupRefusesJumboWhenDgramLimitIsSmall(t *testing.T) {
	dgramMu.Lock()
	prev := readDgramLimits
	readDgramLimits = func() (int, int, error) { return 2048, 4096, nil }
	dgramMu.Unlock()
	t.Cleanup(func() {
		dgramMu.Lock()
		readDgramLimits = prev
		dgramMu.Unlock()
	})
	on := DefaultSupervisor()
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	okMTU := VMNetwork{Mode: VMNetworkUserspace, MTU: DefaultNetMTU}
	if err := CheckStartup(&okMTU, on); err != nil {
		t.Fatal(err)
	}
	jumbo := VMNetwork{Mode: VMNetworkUserspace, MTU: 9000}
	err := CheckStartup(&jumbo, on)
	if err == nil || !strings.Contains(err.Error(), "net.local.dgram.maxdgram") || !strings.Contains(err.Error(), "EMSGSIZE") {
		t.Fatalf("err %v", err)
	}
	// NAT does not send unix datagrams of this size.
	nat := VMNetwork{Mode: VMNetworkNAT, MTU: 9000}
	if err := CheckStartup(&nat, DefaultSupervisor()); err != nil {
		t.Fatal(err)
	}
	dgramMu.Lock()
	readDgramLimits = func() (int, int, error) { return 65535, 4096, nil }
	dgramMu.Unlock()
	recvLimited := VMNetwork{Mode: VMNetworkUserspace, MTU: 9000}
	err = CheckStartup(&recvLimited, on)
	if err == nil || !strings.Contains(err.Error(), "net.local.dgram.recvspace=4096") {
		t.Fatalf("err %v", err)
	}
}

func TestCheckStartupSkipsDgramWhenTheHostHasNoSysctl(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin publishes net.local.dgram; the refusal is covered with an injected limit")
	}
	on := DefaultSupervisor()
	on.Mode = ModeOn
	on.RunDir = t.TempDir()
	jumbo := VMNetwork{Mode: VMNetworkUserspace, MTU: 9000}
	if err := CheckStartup(&jumbo, on); err != nil {
		t.Fatal(err)
	}
}
