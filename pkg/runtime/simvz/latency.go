package simvz

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Phase names select one histogram in a latency profile.
const (
	PhaseClonefile      = "clonefile"
	PhaseStartRunning   = "start_running"
	PhaseVsockConnect   = "vsock_connect"
	PhaseAdopt          = "adopt"
	PhaseStopStopped    = "stop_stopped"
	PhaseStoppedXPCExit = "stopped_xpc_exit"
	// PhaseStart is the error-catalog key for a failed Start, not a latency.
	PhaseStart = "start"
	// PhaseConnect is the error-catalog key for the pre-boot refusal window.
	PhaseConnect = "connect"
)

// LatencyProfile replays per-phase latencies and an NSError catalog loaded
// from JSONL. Delay is the p50, so a replay is deterministic.
//
// Source "example" is placeholder data and Measured is false. Source
// "hardware" is the only value that reports Measured. ReplayErrors is not
// in the file; a test sets it when the catalog should fail Start.
type LatencyProfile struct {
	Source       string
	Note         string
	ReplayErrors bool

	phases map[string]phaseHist
	errs   []catalogEntry
}

type phaseHist struct {
	p10, p50, p95, p99, max time.Duration
	refused                 int
}

type catalogEntry struct {
	Phase  string
	Domain string
	Code   int
	Name   string
	Errno  string
}

type profileError struct {
	domain string
	code   int
	name   string
	errno  syscall.Errno
}

func (e *profileError) Error() string {
	if e == nil {
		return "simvz: profile error"
	}
	return fmt.Sprintf("Error Domain=%s Code=%d %s", e.domain, e.code, e.name)
}

func (e *profileError) Unwrap() error {
	if e == nil || e.errno == 0 {
		return nil
	}
	return e.errno
}

func (e *profileError) Domain() string {
	if e == nil {
		return ""
	}
	return e.domain
}

func (e *profileError) Code() int {
	if e == nil {
		return 0
	}
	return e.code
}

func (e *profileError) FrameworkName() string {
	if e == nil {
		return ""
	}
	return e.name
}

// ExampleProfilePath is the synthetic profile shipped with the simulator.
// The numbers are placeholders, not measurements.
func ExampleProfilePath() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return filepath.Join("testdata", "latency_example.jsonl")
	}
	return filepath.Join(filepath.Dir(file), "testdata", "latency_example.jsonl")
}

// LoadLatencyProfile reads a JSONL profile from path.
func LoadLatencyProfile(path string) (*LatencyProfile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	p, err := ParseLatencyProfile(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// ParseLatencyProfile reads the profile JSONL format.
func ParseLatencyProfile(r io.Reader) (*LatencyProfile, error) {
	sc := bufio.NewScanner(r)
	p := &LatencyProfile{phases: map[string]phaseHist{}}
	n := 0
	sawMeta := false
	for sc.Scan() {
		n++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		var env struct {
			Kind         string `json:"kind"`
			Source       string `json:"source"`
			Note         string `json:"note"`
			Phase        string `json:"phase"`
			P10          string `json:"p10"`
			P50          string `json:"p50"`
			P95          string `json:"p95"`
			P99          string `json:"p99"`
			Max          string `json:"max"`
			RefusedDials int    `json:"refused_dials"`
			Domain       string `json:"nserror_domain"`
			Code         int    `json:"nserror_code"`
			Errno        string `json:"underlying_posix_errno"`
			Name         string `json:"name"`
		}
		if err := json.Unmarshal([]byte(text), &env); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if !sawMeta && env.Kind != "meta" {
			return nil, fmt.Errorf("line %d: first record must be meta", n)
		}
		switch env.Kind {
		case "meta":
			if sawMeta {
				return nil, fmt.Errorf("line %d: duplicate meta", n)
			}
			sawMeta = true
			if env.Source != "example" && env.Source != "hardware" {
				return nil, fmt.Errorf("line %d: source %q", n, env.Source)
			}
			if env.Source == "example" {
				low := strings.ToLower(env.Note)
				if !strings.Contains(low, "placeholder") || !strings.Contains(low, "not measured") {
					return nil, fmt.Errorf("line %d: example note must say placeholder and not measured", n)
				}
			}
			p.Source = env.Source
			p.Note = env.Note
		case "histogram":
			h, err := parsePhaseHist(env.Phase, env.P10, env.P50, env.P95, env.P99, env.Max, env.RefusedDials)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			if _, ok := p.phases[env.Phase]; ok {
				return nil, fmt.Errorf("line %d: duplicate phase %s", n, env.Phase)
			}
			p.phases[env.Phase] = h
		case "error":
			if env.Phase == "" || env.Domain == "" || env.Code == 0 {
				return nil, fmt.Errorf("line %d: error catalog entry is incomplete", n)
			}
			if _, err := errnoByName(env.Errno); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			p.errs = append(p.errs, catalogEntry{
				Phase: env.Phase, Domain: env.Domain, Code: env.Code, Name: env.Name, Errno: env.Errno,
			})
		default:
			return nil, fmt.Errorf("line %d: kind %q", n, env.Kind)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !sawMeta {
		return nil, errors.New("missing meta")
	}
	for _, phase := range []string{PhaseClonefile, PhaseStartRunning, PhaseVsockConnect, PhaseAdopt, PhaseStopStopped, PhaseStoppedXPCExit} {
		if _, ok := p.phases[phase]; !ok {
			return nil, fmt.Errorf("missing phase %s", phase)
		}
	}
	return p, nil
}

func parsePhaseHist(phase, p10s, p50s, p95s, p99s, maxs string, refused int) (phaseHist, error) {
	if phase == "" {
		return phaseHist{}, errors.New("histogram without phase")
	}
	p10, err := time.ParseDuration(p10s)
	if err != nil {
		return phaseHist{}, fmt.Errorf("p10: %w", err)
	}
	p50, err := time.ParseDuration(p50s)
	if err != nil {
		return phaseHist{}, fmt.Errorf("p50: %w", err)
	}
	p95, err := time.ParseDuration(p95s)
	if err != nil {
		return phaseHist{}, fmt.Errorf("p95: %w", err)
	}
	p99, err := time.ParseDuration(p99s)
	if err != nil {
		return phaseHist{}, fmt.Errorf("p99: %w", err)
	}
	max, err := time.ParseDuration(maxs)
	if err != nil {
		return phaseHist{}, fmt.Errorf("max: %w", err)
	}
	if p10 <= 0 || p50 < p10 || p95 < p50 || p99 < p95 || max < p99 {
		return phaseHist{}, fmt.Errorf("phase %s quantiles %s %s %s %s %s", phase, p10, p50, p95, p99, max)
	}
	if refused < 0 {
		return phaseHist{}, errors.New("negative refused_dials")
	}
	return phaseHist{p10: p10, p50: p50, p95: p95, p99: p99, max: max, refused: refused}, nil
}

func errnoByName(name string) (syscall.Errno, error) {
	switch name {
	case "":
		return 0, nil
	case "EAGAIN":
		return syscall.EAGAIN, nil
	case "ECONNREFUSED":
		return syscall.ECONNREFUSED, nil
	case "EPIPE":
		return syscall.EPIPE, nil
	case "ECONNRESET":
		return syscall.ECONNRESET, nil
	case "ENOBUFS":
		return syscall.ENOBUFS, nil
	case "EACCES":
		return syscall.EACCES, nil
	case "EROFS":
		return syscall.EROFS, nil
	default:
		return 0, fmt.Errorf("errno %q", name)
	}
}

// Measured reports whether the file claims to be a hardware capture.
func (p *LatencyProfile) Measured() bool {
	return p != nil && p.Source == "hardware"
}

// Delay is the deterministic replay latency for phase (the p50).
func (p *LatencyProfile) Delay(phase string) time.Duration {
	if p == nil {
		return 0
	}
	return p.phases[phase].p50
}

// Quantiles returns the stored p10, p50, p95, p99, max, and refused-dial
// count for phase. A missing phase is all zeroes.
func (p *LatencyProfile) Quantiles(phase string) (p10, p50, p95, p99, max time.Duration, refused int) {
	if p == nil {
		return 0, 0, 0, 0, 0, 0
	}
	h := p.phases[phase]
	return h.p10, h.p50, h.p95, h.p99, h.max, h.refused
}

// RefusedDials is how many Connect calls return ECONNREFUSED before the
// first success. Only the vsock_connect histogram sets it in the example.
func (p *LatencyProfile) RefusedDials(phase string) int {
	if p == nil {
		return 0
	}
	return p.phases[phase].refused
}

func (p *LatencyProfile) errorFor(phase string) error {
	if p == nil {
		return nil
	}
	for _, e := range p.errs {
		if e.Phase != phase {
			continue
		}
		errno, _ := errnoByName(e.Errno)
		return &profileError{domain: e.Domain, code: e.Code, name: e.Name, errno: errno}
	}
	return nil
}

func (m *machine) profile() *LatencyProfile {
	if m == nil || m.rt == nil {
		return nil
	}
	return m.rt.profile
}

func (m *machine) replayDelay(ctx context.Context, phase string) error {
	p := m.profile()
	if p == nil {
		return nil
	}
	d := p.Delay(phase)
	if d <= 0 || m.clock == nil {
		return nil
	}
	return m.clock.Sleep(ctx, d)
}

func (m *machine) profileFailure(phase string) error {
	p := m.profile()
	if p == nil || !p.ReplayErrors {
		return nil
	}
	return p.errorFor(phase)
}

func (m *machine) armRefusedWindow() {
	p := m.profile()
	if p == nil {
		return
	}
	m.mu.Lock()
	m.refusedLeft = p.RefusedDials(PhaseVsockConnect)
	m.mu.Unlock()
}

func (m *machine) takeRefused() (error, bool) {
	m.mu.Lock()
	if m.refusedLeft <= 0 {
		m.mu.Unlock()
		return nil, false
	}
	m.refusedLeft--
	m.mu.Unlock()
	return m.connectRefusal(), true
}

func (m *machine) connectRefusal() error {
	if p := m.profile(); p != nil {
		if err := p.errorFor(PhaseConnect); err != nil {
			return fmt.Errorf("simvz: connect: %w", err)
		}
	}
	return fmt.Errorf("simvz: connect: %w", syscall.ECONNREFUSED)
}
