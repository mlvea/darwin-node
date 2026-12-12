package config

import (
	"strings"
	"testing"
	"time"
)

func TestRolloutValidate(t *testing.T) {
	for _, ring := range []string{"", "canary", "early", "stable"} {
		r := Rollout{Ring: ring, HostConfigInterval: time.Minute}
		if err := r.Validate(); err != nil {
			t.Fatalf("ring %q: %v", ring, err)
		}
	}
	mixed := Rollout{Ring: " Canary ", HostConfigInterval: time.Minute}
	if err := mixed.Validate(); err != nil {
		t.Fatal(err)
	}
	if mixed.Ring != "canary" {
		t.Fatalf("ring %q", mixed.Ring)
	}
	bad := Rollout{Ring: "prod", HostConfigInterval: time.Minute}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "rollout ring") {
		t.Fatalf("err %v", err)
	}
	def := DefaultRollout()
	if err := def.Validate(); err != nil {
		t.Fatal(err)
	}
	if def.HostConfigInterval != DefaultHostConfigInterval {
		t.Fatalf("interval %s", def.HostConfigInterval)
	}
	zero := Rollout{}
	if err := zero.Validate(); err == nil || !strings.Contains(err.Error(), "host config interval") {
		t.Fatalf("zero interval err %v", err)
	}
	neg := Rollout{HostConfigInterval: -time.Second}
	if err := neg.Validate(); err == nil {
		t.Fatal("negative interval accepted")
	}
}
