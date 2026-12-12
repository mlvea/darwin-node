package hostconfig

import (
	"net"
	"sort"
	"strings"
)

// agentCanon is the flag set that is the same across a fleet when the
// rollout matches. Paths, names, addresses, and credentials are absent.
func agentCanon(a AgentConfig) map[string]any {
	return map[string]any{
		"max_vms":                    a.MaxVMs,
		"warm_slots":                 a.WarmSlots,
		"network_mode":               a.NetworkMode,
		"vm_network":                 a.VMNetwork,
		"allow_nat_workloads":        a.AllowNAT,
		"disable_taint":              a.DisableTaint,
		"reserved_cpu":               a.ReservedCPU,
		"reserved_memory":            a.ReservedMemory,
		"reserved_ephemeral":         a.ReservedEphemeral,
		"slot_memory":                a.SlotMemory,
		"graphics":                   a.Graphics,
		"serial_console":             a.SerialConsole,
		"shutdown_grace":             a.ShutdownGrace,
		"startup_timeout":            a.StartupTimeout,
		"init_timeout":               a.InitTimeout,
		"agent_ready_timeout":        a.AgentReadyTimeout,
		"ip_timeout":                 a.IPTimeout,
		"probe_interval":             a.ProbeInterval,
		"image_gc":                   a.ImageGC,
		"image_gc_high":              a.ImageGCHigh,
		"image_gc_low":               a.ImageGCLow,
		"image_gc_interval":          a.ImageGCInterval,
		"max_image_bytes":            a.MaxImageBytes,
		"max_image_compressed_bytes": a.MaxImageCompressedBytes,
		"image_disk_headroom":        a.ImageDiskHeadroom,
		"image_pull_timeout":         a.ImagePullTimeout,
		"image_read_stall":           a.ImageReadStall,
		"metrics_enabled":            a.MetricsEnabled,
		"cache_writers":              sortedCopy(a.CacheWriters),
		"supervisor_mode":            a.SupervisorMode,
		"supervisor_spawn":           a.SupervisorSpawn,
		"supervisor_deadman":         a.SupervisorDeadman,
		"runtime":                    a.Runtime,
		"log_level":                  a.LogLevel,
		"workers":                    a.Workers,
		"resync":                     a.Resync,
		"listen_port":                int(a.ListenPort),
		"rotate_server_certificates": a.RotateServer,
		"rotate_client_certificates": a.RotateClient,
		"ssh_fallback":               a.SSHFallback,
		"otel_enabled":               a.OTELEnabled,
		"insecure_registries":        registriesWithoutAddresses(a.InsecureRegistries),
		"image_policy_set":           a.ImagePolicySet,
		"rollout_ring":               a.RolloutRing,
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// registriesWithoutAddresses keeps hostname registry policy and drops
// entries that are IP addresses, so a per-host registry IP cannot move
// the fingerprint.
func registriesWithoutAddresses(in []string) []string {
	var out []string
	for _, raw := range in {
		host := raw
		if h, _, err := net.SplitHostPort(raw); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if net.ParseIP(host) != nil {
			continue
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		out = append(out, raw)
	}
	return sortedCopy(out)
}
