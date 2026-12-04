package config

import (
	"strings"
	"testing"
)

func TestRefuseRoot(t *testing.T) {
	if err := RefuseRoot(501, false); err != nil {
		t.Fatal(err)
	}
	if err := RefuseRoot(0, true); err != nil {
		t.Fatal(err)
	}
	err := RefuseRoot(0, false)
	if err == nil {
		t.Fatal("root start was allowed")
	}
	msg := err.Error()
	for _, needle := range []string{"euid 0", "_darwinnode", "--allow-root", "keybag"} {
		if !strings.Contains(msg, needle) {
			t.Fatalf("error %q missing %q", msg, needle)
		}
	}
}
