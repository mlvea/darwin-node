package hostconfig

// Labels, annotations, and the node condition an external reconciler
// reads. desired-config-hash and desired-config-components are written
// by the operator. This process writes the others.
const (
	LabelConfigHash      = "darwin.node/config-hash"
	LabelHostOSBuild     = "darwin.node/host-os-build"
	LabelHostOSVersion   = "darwin.node/host-os-version"
	LabelAgentVersion    = "darwin.node/agent-version"
	LabelSupervisorWire  = "darwin.node/supervisor-wire-major"
	LabelRolloutRing     = "darwin.node/rollout-ring"
	AnnAppliedConfigHash = "darwin.node/applied-config-hash"
	AnnGuestProtoRange   = "darwin.node/guest-proto-range"
	AnnDesiredConfigHash = "darwin.node/desired-config-hash"
	AnnDesiredComponents = "darwin.node/desired-config-components"
	ConditionHostConfig  = "HostConfigCurrent"
)

// SanitizeLabelValue makes s a Kubernetes label value: at most 63
// characters, alphanumeric with '-', '_' and '.', starting and ending
// on an alphanumeric. An empty result means the label should be omitted.
func SanitizeLabelValue(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
			b = append(b, c)
		default:
			if len(b) > 0 && b[len(b)-1] != '-' {
				b = append(b, '-')
			}
		}
	}
	for len(b) > 0 && isLabelTrim(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && isLabelTrim(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	if len(b) > 63 {
		b = b[:63]
		for len(b) > 0 && isLabelTrim(b[len(b)-1]) {
			b = b[:len(b)-1]
		}
	}
	return string(b)
}

func isLabelTrim(c byte) bool {
	return c == '-' || c == '_' || c == '.'
}
