package main

import (
	"strings"
	"testing"
	"time"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
)

func TestMaxActiveDeadlineFlagAndEnv(t *testing.T) {
	prev := dnconfig.MaxActiveDeadline()
	t.Cleanup(func() { dnconfig.SetMaxActiveDeadline(prev) })

	cases := []struct {
		name string
		env  string
		set  bool
		args []string
		want time.Duration
		bad  string
	}{
		{name: "default", env: "", set: true, want: 90 * time.Minute},
		{name: "env", env: "15m", set: true, want: 15 * time.Minute},
		{name: "flag beats env", env: "15m", set: true, args: []string{"--max-active-deadline", "10m"}, want: 10 * time.Minute},
		{name: "zero disables", args: []string{"--max-active-deadline", "0"}, want: 0},
		{name: "negative flag", args: []string{"--max-active-deadline", "-1s"}, bad: "negative"},
		{name: "bad env", env: "soon", set: true, bad: "DARWIN_NODE_MAX_ACTIVE_DEADLINE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(dnconfig.EnvMaxActiveDeadline, tc.env)
			}
			_, err := resolveForTest(t, nil, tc.args)
			if tc.bad != "" {
				if err == nil || !strings.Contains(err.Error(), tc.bad) {
					t.Fatalf("error %v, want it to mention %s", err, tc.bad)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := dnconfig.MaxActiveDeadline(); got != tc.want {
				t.Fatalf("ceiling %s, want %s", got, tc.want)
			}
		})
	}
}
