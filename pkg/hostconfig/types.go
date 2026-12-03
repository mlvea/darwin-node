package hostconfig

import "context"

// Input is everything Fingerprint may read. Fields on Agent that name
// this machine, its addresses, or its credentials are ignored.
type Input struct {
	BinaryPath        string
	SupervisorEnabled bool
	// SupervisorBinary is the on-disk supervisor. Empty, when the
	// supervisor is enabled, hashes BinaryPath: the agent and the
	// supervisor are the same file unless a path is configured.
	SupervisorBinary string
	// WireMajor overrides pkg/supervisor.WireMajor when set. Empty
	// while the supervisor is disabled stays empty.
	WireMajor     string
	GuestProtoMin int
	GuestProtoMax int
	// Plists are launchd plist paths. A missing file is recorded as
	// absent. The directory is not part of the hash; the base name is.
	Plists []string
	// PfAnchor is the pf anchor file. Empty means the anchor is not
	// configured. A configured path that is missing is "absent".
	PfAnchor     string
	Agent        AgentConfig
	Probe        Prober
	AgentVersion string
}

// AgentConfig is the normalised runtime flag set. The identity and
// secret fields exist so a caller can pass the raw config through and
// a test can prove they do not change the fingerprint.
type AgentConfig struct {
	MaxVMs                  int
	WarmSlots               int
	NetworkMode             string
	VMNetwork               string
	AllowNAT                bool
	DisableTaint            bool
	ReservedCPU             string
	ReservedMemory          string
	ReservedEphemeral       string
	SlotMemory              string
	Graphics                string
	SerialConsole           bool
	ShutdownGrace           string
	StartupTimeout          string
	InitTimeout             string
	AgentReadyTimeout       string
	IPTimeout               string
	ProbeInterval           string
	ImageGC                 bool
	ImageGCHigh             int
	ImageGCLow              int
	ImageGCInterval         string
	MaxImageBytes           int64
	MaxImageCompressedBytes int64
	ImageDiskHeadroom       int64
	ImagePullTimeout        string
	ImageReadStall          string
	MetricsEnabled          bool
	CacheWriters            []string
	SupervisorMode          string
	SupervisorSpawn         string
	SupervisorDeadman       string
	Runtime                 string
	LogLevel                string
	Workers                 int
	Resync                  string
	ListenPort              int32
	RotateServer            bool
	RotateClient            bool
	SSHFallback             bool
	OTELEnabled             bool
	InsecureRegistries      []string
	ImagePolicySet          bool
	RolloutRing             string

	NodeName            string
	ProviderID          string
	Serial              string
	PlatformUUID        string
	IPs                 []string
	MACs                []string
	ListenAddress       string
	BridgeInterface     string
	CacheDir            string
	KubeConfig          string
	CertPEM             string
	KeyPEM              string
	Tokens              []string
	PullSecrets         []string
	CacheContents       string
	MetricsAddress      string
	CertPath            string
	KeyPath             string
	ClientCA            string
	CertDir             string
	BootstrapKubeconfig string
	SSHPrivateKey       string
	SSHPrivateKeyB64    string
	SSHPassword         string
	SSHKnownHosts       string
	SSHHostKey          string
	SSHUser             string
	OTELEndpoint        string
	ImagePolicyPath     string
	VZTraceOut          string
	WarmImage           string
}

// Prober reads host invariants. The darwin implementation shells out.
// Tests and Linux use Static.
type Prober interface {
	Probe(context.Context) (Probe, error)
}

// Probe is one sample. Invariants are filtered through the allowlist
// before they are hashed. OSBuild and OSVersion are drain-gated and
// are not hashed.
type Probe struct {
	Invariants map[string]string
	OSBuild    string
	OSVersion  string
}

// Static is a Prober with a fixed sample.
type Static struct {
	Invariants map[string]string
	OSBuild    string
	OSVersion  string
}

func (s Static) Probe(context.Context) (Probe, error) {
	return Probe(s), nil
}

// Report is one successful fingerprint. Ready is true. Canonical is the
// JSON that was hashed and is safe to log: it has no per-host secrets.
type Report struct {
	Hash       string
	Prefix     string
	Canonical  []byte
	Components map[string]string
	OSBuild    string
	OSVersion  string
	AutoUpdate bool
	WireMajor  string
	Ready      bool
	GuestProto string
}

// Verdict is the HostConfigCurrent condition, without Kubernetes types.
type Verdict struct {
	Status  string
	Reason  string
	Message string
}
