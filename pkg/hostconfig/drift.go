package hostconfig

import "strings"

// Component comparison order. The first desired key that differs from
// the applied value selects the condition reason.
var driftOrder = []struct {
	key    string
	reason string
}{
	{"darwin_node_sha256", "BinaryDrift"},
	{"supervisor_sha256", "BinaryDrift"},
	{"supervisor_wire_major", "BinaryDrift"},
	{"pf_anchor_sha256", "PfDrift"},
	{"launchd_plists_sha256", "PlistDrift"},
	{"host_invariants", "SysctlDrift"},
	{"guest_proto_range", "ConfigDrift"},
	{"agent_config_sha256", "ConfigDrift"},
}

// Decide compares an applied report with the operator's desired hash.
// badJSON means darwin.node/desired-config-components did not parse.
// AutoUpdateEnabled wins over a hash match: a Mac that will install
// updates on its own is not a current canary, whatever the hash says.
func Decide(r Report, desired string, comps map[string]string, badJSON bool) Verdict {
	if !r.Ready {
		return Verdict{Status: "Unknown", Reason: "HostConfigPending", Message: "host config has not been probed yet"}
	}
	if r.AutoUpdate {
		return Verdict{Status: "False", Reason: "AutoUpdateEnabled", Message: "automatic macOS updates are on"}
	}
	desired = strings.TrimSpace(desired)
	if desired == "" {
		return Verdict{Status: "Unknown", Reason: "NoDesiredHash", Message: "darwin.node/desired-config-hash is unset"}
	}
	if desired == r.Hash {
		return Verdict{Status: "True", Reason: "ConfigMatch", Message: "applied config matches desired-config-hash"}
	}
	if badJSON {
		return Verdict{Status: "False", Reason: "ConfigDrift", Message: "desired-config-components is not JSON"}
	}
	if reason, key := firstDrift(r.Components, comps); reason != "" {
		return Verdict{Status: "False", Reason: reason, Message: key + " differs"}
	}
	return Verdict{Status: "False", Reason: "ConfigDrift", Message: "applied config does not match desired-config-hash"}
}

func firstDrift(applied, desired map[string]string) (reason, key string) {
	if len(desired) == 0 {
		return "", ""
	}
	for _, row := range driftOrder {
		want, ok := desired[row.key]
		if !ok {
			continue
		}
		if applied[row.key] != want {
			return row.reason, row.key
		}
	}
	return "", ""
}
