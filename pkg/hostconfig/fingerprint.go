package hostconfig

import (
	"context"
	"fmt"
	"strconv"

	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/supervisor"
)

// Fingerprint hashes the reconcilable host state in in. A missing plist
// or anchor is recorded. A missing binary, or a prober error, is returned
// so the caller can keep the last good report.
func Fingerprint(ctx context.Context, in Input) (Report, error) {
	binHash, err := hashBinary(in.BinaryPath)
	if err != nil {
		return Report{}, err
	}
	supHash := ""
	wire := ""
	if in.SupervisorEnabled {
		path := in.SupervisorBinary
		if path == "" {
			path = in.BinaryPath
		}
		supHash, err = hashBinary(path)
		if err != nil {
			return Report{}, err
		}
		wire = in.WireMajor
		if wire == "" {
			wire = strconv.Itoa(supervisor.WireMajor)
		}
	}
	min, max := in.GuestProtoMin, in.GuestProtoMax
	if min == 0 && max == 0 {
		min, max = guest.MinProtocol, guest.MaxProtocol
	}
	proto := fmt.Sprintf("%d..%d", min, max)

	plists, err := plistComponent(in.Plists)
	if err != nil {
		return Report{}, err
	}
	pf, err := pfComponent(in.PfAnchor)
	if err != nil {
		return Report{}, err
	}
	inv, osBuild, osVersion, err := readInvariants(ctx, in.Probe)
	if err != nil {
		return Report{}, err
	}
	agentRaw, err := canonicalJSON(agentCanon(in.Agent))
	if err != nil {
		return Report{}, err
	}
	invRaw, err := canonicalJSON(inv)
	if err != nil {
		return Report{}, err
	}
	doc := map[string]any{
		"agent_config_sha256":   sha256Hex(agentRaw),
		"darwin_node_sha256":    binHash,
		"guest_proto_range":     proto,
		"host_invariants":       inv,
		"launchd_plists_sha256": plists,
		"pf_anchor_sha256":      pf,
		"supervisor_sha256":     supHash,
		"supervisor_wire_major": wire,
	}
	canonical, err := canonicalJSON(doc)
	if err != nil {
		return Report{}, err
	}
	sum := sha256Hex(canonical)
	return Report{
		Hash:      sum,
		Prefix:    sum[:16],
		Canonical: canonical,
		Components: map[string]string{
			"agent_config_sha256":   sha256Hex(agentRaw),
			"darwin_node_sha256":    binHash,
			"guest_proto_range":     proto,
			"host_invariants":       sha256Hex(invRaw),
			"launchd_plists_sha256": plists,
			"pf_anchor_sha256":      pf,
			"supervisor_sha256":     supHash,
			"supervisor_wire_major": wire,
		},
		OSBuild:    osBuild,
		OSVersion:  osVersion,
		AutoUpdate: autoUpdateOn(inv),
		WireMajor:  wire,
		Ready:      true,
		GuestProto: proto,
	}, nil
}

func readInvariants(ctx context.Context, p Prober) (map[string]string, string, string, error) {
	if p == nil {
		return map[string]string{}, "", "", nil
	}
	sample, err := p.Probe(ctx)
	if err != nil {
		return nil, "", "", err
	}
	return filterInvariants(sample.Invariants), sample.OSBuild, sample.OSVersion, nil
}
