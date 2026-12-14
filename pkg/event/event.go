package event

import (
	"context"
	"log/slog"
)

// Recorder is a subset of kubelet events. Implementations must not panic.
type Recorder interface {
	Normal(ctx context.Context, reason, message string)
	Warn(ctx context.Context, reason, message string)
}

// Nop is a no-op recorder.
type Nop struct{}

func (Nop) Normal(context.Context, string, string) {}
func (Nop) Warn(context.Context, string, string)   {}

// Slog records to slog.
type Slog struct{ L *slog.Logger }

func (s Slog) Normal(_ context.Context, reason, message string) {
	log := slog.Default()
	if s.L != nil {
		log = s.L
	}
	log.Info("event", "reason", reason, "message", message)
}

func (s Slog) Warn(_ context.Context, reason, message string) {
	log := slog.Default()
	if s.L != nil {
		log = s.L
	}
	log.Warn("event", "reason", reason, "message", message)
}

// Reasons.
const (
	ReasonPulling             = "Pulling"
	ReasonPulled              = "Pulled"
	ReasonCreated             = "Created"
	ReasonStarting            = "Starting"
	ReasonVMDialing           = "VMDialing"
	ReasonStarted             = "Started"
	ReasonCompleted           = "Completed"
	ReasonFailed              = "Failed"
	ReasonFailedCreate        = "FailedCreate"
	ReasonFailedStart         = "FailedStart"
	ReasonKilling             = "Killing"
	ReasonVMCapacityExhausted = "VMCapacityExhausted"
	ReasonGuestAgent          = "GuestAgent"
	ReasonGuestAgentRedial    = "GuestAgentRedial"
	ReasonProbeFailed         = "ProbeFailed"
	ReasonBackOff             = "BackOff"
	ReasonPreStopFailed       = "FailedPreStopHook"
	ReasonPostStartFailed     = "FailedPostStartHook"
	ReasonVMRestarted         = "VMRestarted"
	ReasonPodIPChanged        = "PodIPChanged"
	ReasonInitStarted         = "InitContainerStarted"
	ReasonInitExited          = "InitContainerExited"
	ReasonWarmBooted          = "WarmVMBooted"
	ReasonWarmAdopted         = "WarmVMAdopted"
	ReasonWarmEvicted         = "WarmVMEvicted"
	ReasonCacheRestored       = "CacheRestored"
	ReasonCacheSaved          = "CacheSnapshotSaved"
	ReasonCacheReadOnly       = "CacheReadOnly"
	ReasonDraining            = "NodeDraining"
	ReasonNodeRestarted       = "NodeRestarted"
	ReasonEmptyDirExceeded    = "EmptyDirSizeExceeded"
	ReasonTokenRefreshFailed  = "TokenRefreshFailed"
	ReasonTokenRefreshed      = "ServiceAccountTokenRefreshed"
	ReasonTokenExpired        = "ServiceAccountTokenExpired"
	ReasonImageEvicted        = "ImageEvicted"
	ReasonCacheEvicted        = "CacheEvicted"
	// ReasonUserspaceNetPolicyUnsupported is a userspace-gateway pod
	// whose supervisor did not advertise capability netpolicy. A new
	// pod is not started. A pod already running is held until that
	// supervisor exits.
	ReasonUserspaceNetPolicyUnsupported = "UserspaceNetPolicyUnsupported"
	// ReasonNetPolicyRBAC is the one-shot warning when list/watch of
	// the snapshot inputs is forbidden. Gateways stay default-deny.
	ReasonNetPolicyRBAC = "NetPolicyRBAC"
	// ReasonVMNetworkNATDeprecated is logged at startup and recorded on
	// the Node when --vm-network=nat is still selected.
	ReasonVMNetworkNATDeprecated = "VMNetworkNATDeprecated"
	// ReasonPodFinalizeFailed is a grace-0 API delete that failed after
	// the VM had already stopped. The engine Delete still succeeds.
	ReasonPodFinalizeFailed = "PodFinalizeFailed"
)
