//go:build darwin && arm64

package vz

import (
	"testing"

	vzapi "github.com/Code-Hex/vz/v3"
)

func TestClassifyFrameworkErr(t *testing.T) {
	ns := &vzapi.NSError{
		Domain:   "VZErrorDomain",
		Code:     3,
		UserInfo: `NSPOSIXErrorDomain Code=1`,
	}
	got := classifyFrameworkErr(ns)
	if got.Domain != "VZErrorDomain" || got.Code != 3 || got.Name != "VZErrorInvalidVirtualMachineState" || got.Errno != "" {
		t.Fatalf("%+v", got)
	}
	ns.UserInfo = `NSPOSIXErrorDomain Code=32`
	got = classifyFrameworkErr(ns)
	if got.Errno != "EPIPE" {
		t.Fatalf("%+v", got)
	}
}
