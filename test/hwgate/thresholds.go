package hwgate

import "time"

// Stage 0 is the host pre-flight. It has to finish inside Stage0Budget.
const (
	Stage0Budget        = 30 * time.Second
	MinNOFILE           = 65536
	MaxUnixSocketPath   = 96
	MinAPFSFreeBytes    = 250 << 30
	VMSlots             = 2
	RequiredEntitlement = "com.apple.security.virtualization"
)

// Stage 1 is three sequential cold boots on one VM slot.
const (
	Stage1ColdBoots       = 3
	Stage1ClonefileP50    = 15 * time.Millisecond
	Stage1ClonefileP95    = 50 * time.Millisecond
	Stage1ClonefileMax    = 200 * time.Millisecond
	Stage1StartRunningP95 = 3 * time.Second
	Stage1ColdBootP50     = 32 * time.Second
	Stage1ColdBootP95     = 45 * time.Second
	Stage1ColdBootHard    = 75 * time.Second
	Stage1StopP95         = 4 * time.Second
	Stage1StopMax         = 10 * time.Second
)

// Stage 2 is the real-VZ contract under the race detector.
const (
	Stage2Lifecycles   = 20
	Stage2RaceWarnings = 0
	Stage2ObjCAborts   = 0
	Stage2Drain        = 5 * time.Second
)

// Stage 3 is the security set: identity, entropy, read-only virtio-fs,
// and a vsock flood that must not leak descriptors.
const (
	Stage3Pods          = 6
	Stage3Concurrent    = 2
	Stage3Sequential    = 4
	Stage3BadReseed     = time.Second
	Stage3OversizeFrame = 100 << 20
	Stage3VsockFlood    = 1000
)

// Multi-tenant network isolation is scored inside stage 3 from the guest
// probe JSON. NetIsolationMinBoots is strictly more than 300 sequential
// pod boots. The synthetic gateway is the userspace stack's address;
// guests may use it only for DHCP and DNS.
const (
	NetIsolationSlots         = 2
	NetIsolationMinBoots      = 301
	NetIsolationDHCPMACs      = 256
	NetIsolationGateway       = "100.64.0.1"
	NetIsolationResultVersion = 1
	NetIsolationKubeletPort   = 10250
	NetIsolationSSHPort       = 22
	NetIsolationVNCPort       = 5900
	NetIsolationMetadataPort  = 80
)

// Stage 4A is a blocking hour of chaos on two slots.
const (
	Stage4ADuration            = 60 * time.Minute
	Stage4APods                = 40
	Stage4AAdoptPasses         = 500
	Stage4ANodeKills           = 10
	Stage4AReadopt             = 2 * time.Second
	Stage4ASupervisorKills     = 5
	Stage4ASupervisorDetectP95 = 500 * time.Millisecond
	Stage4ASupervisorDetectMax = 2 * time.Second
	Stage4AWedgedReclaim       = 13 * time.Second
)

// Stage 4B is the 24h soak. Drain numbers are checked after the run plus
// Stage4BCooldown. Stage4BMemoryPerVM is the guest RAM each of the two
// slots is asked for under the memory-pressure skeleton.
const (
	Stage4BDuration        = 24 * time.Hour
	Stage4BMinPods         = 1000
	Stage4BCooldown        = 10 * time.Second
	Stage4BRSSDrift        = 15 << 20
	Stage4BUnreclaimedAPFS = 16 << 20
	Stage4BMachPortSlack   = 2
	Stage4BMemoryPerVM     = 18 << 30
)

// Process names the pre-flight counts. A quiet host has none of them.
const (
	VZHelperProcess = "com.apple.Virtualization.VirtualMachine"
	SlotJobPrefix   = "io.darwin-node.slot-"
)
