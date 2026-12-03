package main

import (
	"context"
	"fmt"
	"time"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/guest"
	"github.com/mlvea/darwin-node/pkg/hostconfig"
	"github.com/mlvea/darwin-node/pkg/node"
	"github.com/mlvea/darwin-node/pkg/observability"
	"github.com/mlvea/darwin-node/pkg/supervisor"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
)

func installHostConfigMetrics(m *observability.Metrics) {
	if m == nil || m.Registry == nil {
		return
	}
	observability.RegisterHostConfig(m.Registry)
	supervisor.SetAdoptFailureHook(observability.NoteSupervisorAdoptFailure)
}

// startHostConfig begins the fingerprint loop. It returns before the
// first probe. A nil client skips the annotation watch; the ticker
// still runs.
func startHostConfig(ctx context.Context, np *node.StatusProvider, cs kubernetes.Interface, cfg dnconfig.Config) {
	if np == nil {
		return
	}
	roll := dnconfig.RolloutFrom(ctx)
	in := hostConfigInputFrom(ctx, cfg)
	node.StartHostConfig(ctx, np, node.HostConfigLoop{
		Interval:     roll.HostConfigInterval,
		Ring:         roll.Ring,
		AgentVersion: dnconfig.Version,
		GuestProto:   fmt.Sprintf("%d..%d", guest.MinProtocol, guest.MaxProtocol),
		Compute: func(ctx context.Context) (hostconfig.Report, error) {
			return hostconfig.Fingerprint(ctx, in)
		},
		Annotations: node.WatchHostConfigAnnotations(ctx, cs, cfg.NodeName),
		Gauge:       observability.SetHostConfigCurrent,
	})
}

func hostConfigInputFrom(ctx context.Context, cfg dnconfig.Config) hostconfig.Input {
	roll := dnconfig.RolloutFrom(ctx)
	sup := dnconfig.SupervisorFrom(ctx)
	vm := dnconfig.VMNetworkFrom(ctx)
	return hostconfig.Input{
		SupervisorEnabled: sup.Enabled(),
		SupervisorBinary:  roll.SupervisorBinary,
		Plists:            append([]string(nil), roll.LaunchdPlists...),
		PfAnchor:          roll.PfAnchor,
		AgentVersion:      dnconfig.Version,
		Probe:             hostconfig.NewOSProber(),
		Agent:             agentConfigView(cfg, roll, sup, vm),
	}
}

func agentConfigView(cfg dnconfig.Config, roll dnconfig.Rollout, sup dnconfig.Supervisor, vm dnconfig.VMNetwork) hostconfig.AgentConfig {
	return hostconfig.AgentConfig{
		MaxVMs:                  cfg.MaxVMs,
		WarmSlots:               cfg.WarmSlots,
		NetworkMode:             string(cfg.NetworkMode),
		VMNetwork:               vm.Mode,
		AllowNAT:                cfg.AllowNATWorkloads,
		DisableTaint:            cfg.DisableTaint,
		ReservedCPU:             qty(cfg.ReservedCPU),
		ReservedMemory:          qty(cfg.ReservedMemory),
		ReservedEphemeral:       qty(cfg.ReservedEphemeral),
		SlotMemory:              qty(cfg.SlotMemoryCap),
		Graphics:                graphicsString(cfg),
		SerialConsole:           cfg.SerialConsole,
		ShutdownGrace:           dur(cfg.ShutdownGrace),
		StartupTimeout:          dur(cfg.StartupTimeout),
		InitTimeout:             dur(cfg.InitTimeout),
		AgentReadyTimeout:       dur(cfg.AgentReadyTimeout),
		IPTimeout:               dur(cfg.IPTimeout),
		ProbeInterval:           dur(cfg.ProbeInterval),
		ImageGC:                 cfg.ImageGC,
		ImageGCHigh:             cfg.ImageGCHigh,
		ImageGCLow:              cfg.ImageGCLow,
		ImageGCInterval:         dur(cfg.ImageGCInterval),
		MaxImageBytes:           cfg.MaxImageBytes,
		MaxImageCompressedBytes: cfg.MaxImageCompressedBytes,
		ImageDiskHeadroom:       cfg.ImageDiskHeadroom,
		ImagePullTimeout:        dur(cfg.ImagePullTimeout),
		ImageReadStall:          dur(cfg.ImageReadStall),
		MetricsEnabled:          !dnconfig.MetricsDisabled(cfg.MetricsAddress),
		CacheWriters:            append([]string(nil), cfg.CacheWriters...),
		SupervisorMode:          sup.Mode,
		SupervisorSpawn:         sup.Spawn,
		SupervisorDeadman:       dur(sup.Deadman),
		Runtime:                 string(cfg.Runtime),
		LogLevel:                cfg.LogLevel,
		Workers:                 cfg.Workers,
		Resync:                  dur(cfg.Resync),
		ListenPort:              cfg.ListenPort,
		RotateServer:            cfg.RotateServerCertificates,
		RotateClient:            cfg.RotateClientCertificates,
		SSHFallback:             cfg.EnableSSHFallback,
		OTELEnabled:             cfg.OTELEndpoint != "",
		InsecureRegistries:      append([]string(nil), cfg.InsecureRegistries...),
		ImagePolicySet:          cfg.ImagePolicyPath != "",
		RolloutRing:             roll.Ring,

		NodeName:            cfg.NodeName,
		ProviderID:          cfg.ProviderID,
		ListenAddress:       cfg.ListenAddress,
		BridgeInterface:     cfg.BridgeInterface,
		CacheDir:            cfg.CacheDir,
		KubeConfig:          cfg.KubeConfig,
		MetricsAddress:      cfg.MetricsAddress,
		CertPath:            cfg.CertPath,
		KeyPath:             cfg.KeyPath,
		ClientCA:            cfg.ClientCA,
		CertDir:             cfg.CertDir,
		BootstrapKubeconfig: cfg.BootstrapKubeconfig,
		SSHPrivateKey:       cfg.SSHPrivateKey,
		SSHPrivateKeyB64:    cfg.SSHPrivateKeyB64,
		SSHPassword:         cfg.SSHPassword,
		SSHKnownHosts:       cfg.SSHKnownHosts,
		SSHHostKey:          cfg.SSHHostKey,
		SSHUser:             cfg.SSHUser,
		OTELEndpoint:        cfg.OTELEndpoint,
		ImagePolicyPath:     cfg.ImagePolicyPath,
		VZTraceOut:          cfg.VZTraceOut,
		WarmImage:           cfg.WarmImage,
	}
}

func qty(q resource.Quantity) string { return q.String() }

func dur(d time.Duration) string { return d.String() }

func graphicsString(cfg dnconfig.Config) string {
	g := cfg.Graphics
	if !g.Enabled {
		return "none"
	}
	return fmt.Sprintf("%dx%d@%d", g.Width, g.Height, g.PPI)
}
