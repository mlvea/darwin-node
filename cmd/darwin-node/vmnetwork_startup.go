package main

import (
	"context"
	"log/slog"
	"sync"

	dnconfig "github.com/mlvea/darwin-node/pkg/config"
	"github.com/mlvea/darwin-node/pkg/event"
)

// netMTU is the file-handle MTU chosen at process start. vzRuntimeOptions
// reads it so the Virtualization.framework runtime can be built without
// changing the options helper's signature. The supervisor child parses
// --vm-net-mtu itself; this value is for the process that called the hook.
var (
	netMTUMu sync.Mutex
	netMTU   int
)

// noteVMNetworkStartup records the MTU and, for the deprecated NAT
// attachment, logs a warning. CheckStartup has already normalized vmnet.
func noteVMNetworkStartup(v dnconfig.VMNetwork) {
	netMTUMu.Lock()
	netMTU = v.MTU
	netMTUMu.Unlock()
	if !v.NAT() {
		return
	}
	slog.Warn(dnconfig.NATDeprecationMessage)
	event.Slog{}.Warn(context.Background(), event.ReasonVMNetworkNATDeprecated, dnconfig.NATDeprecationMessage)
}

func startupNetMTU() int {
	netMTUMu.Lock()
	defer netMTUMu.Unlock()
	if netMTU == 0 {
		return dnconfig.DefaultNetMTU
	}
	return netMTU
}
