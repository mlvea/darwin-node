package main

import (
	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/runtime"
)

// vzRuntimeOptions is the Virtualization.framework backend configuration.
// fileHandleNetwork is set in the per-VM supervisor process.
func vzRuntimeOptions(cfg dnconfig.Config, fileHandleNetwork bool) runtime.Options {
	return runtime.Options{
		CacheDir:          cfg.CacheDir,
		NetworkMode:       cfg.NetworkMode,
		BridgeDevice:      cfg.BridgeInterface,
		Graphics:          cfg.Graphics,
		HostAgentVer:      dnconfig.Version,
		SerialConsole:     cfg.SerialConsole,
		FileHandleNetwork: fileHandleNetwork,
		VZTraceOut:        cfg.VZTraceOut,
		NetMTU:            startupNetMTU(),
	}
}
