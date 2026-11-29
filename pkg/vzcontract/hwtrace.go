package vzcontract

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ExampleHWTracePath is the synthetic hardware-schema trace. It is
// placeholder data: source is example, and the note says it was not
// measured on hardware.
func ExampleHWTracePath() string {
	return filepath.Join(TestdataDir(), "hw", "example_transition.jsonl")
}

// HWTrace is the hardware-recording schema. It is a sibling of the Day-1
// op traces, not a replacement: those files stay source "derived".
//
// A transition is (pre_state, action) -> intermediate states, post_state,
// and callback order. kind state_change is StateChangedNotify (KVO).
// kind completion_handler is the framework completionHandler.
// kind delegate_guest_did_stop is guestDidStop.
type HWTrace struct {
	Source      string
	Note        string
	Transitions []Transition
	Rejected    []Rejected
	Errors      []NSErrorRec
	Histograms  []Histogram
	Vsock       *VsockObs
	Resources   []ResourceMark
}

// Transition is one ordering the runtime must be able to produce.
type Transition struct {
	PreState     string   `json:"pre_state"`
	Action       string   `json:"action"`
	Intermediate []string `json:"intermediate"`
	PostState    string   `json:"post_state"`
	Callbacks    []Event  `json:"callbacks"`
	Order        string   `json:"order,omitempty"`
}

// Rejected is a (pre_state, action) the trace says the framework refuses.
// SimVZ must refuse it too, with this NSError, and leave the state alone.
type Rejected struct {
	PreState        string `json:"pre_state"`
	Action          string `json:"action"`
	NSErrorDomain   string `json:"nserror_domain"`
	NSErrorCode     int    `json:"nserror_code"`
	UnderlyingErrno string `json:"underlying_posix_errno,omitempty"`
	Name            string `json:"name,omitempty"`
}

// NSErrorRec is one catalogued framework error.
type NSErrorRec struct {
	Phase           string `json:"phase"`
	NSErrorDomain   string `json:"nserror_domain"`
	NSErrorCode     int    `json:"nserror_code"`
	UnderlyingErrno string `json:"underlying_posix_errno,omitempty"`
	Name            string `json:"name,omitempty"`
}

// Histogram is a per-phase latency summary. Durations in the example file
// are placeholders.
type Histogram struct {
	Phase        string
	P10          time.Duration
	P50          time.Duration
	P95          time.Duration
	P99          time.Duration
	Max          time.Duration
	RefusedDials int
}

// VsockObs records buffer goals and the errno class of a write after the
// guest agent is killed, plus what SHUT_WR does to the peer read.
type VsockObs struct {
	SOSndBuf            int      `json:"so_sndbuf"`
	SORcvBuf            int      `json:"so_rcvbuf"`
	WriteAfterGuestKill []string `json:"write_after_guest_kill"`
	ShutWR              string   `json:"shut_wr"`
	Note                string   `json:"note,omitempty"`
}

// ResourceMark is a per-phase high-water sample.
type ResourceMark struct {
	Phase              string `json:"phase"`
	FDCount            int    `json:"fd_count"`
	MachPortCount      int    `json:"mach_port_count"`
	PhysFootprintBytes int64  `json:"phys_footprint_bytes"`
	APFSFreeBytes      int64  `json:"apfs_free_bytes"`
	Note               string `json:"note,omitempty"`
}

type hwEnvelope struct {
	Kind            string   `json:"kind"`
	Source          string   `json:"source"`
	Note            string   `json:"note"`
	Phase           string   `json:"phase"`
	PreState        string   `json:"pre_state"`
	Action          string   `json:"action"`
	Intermediate    []string `json:"intermediate"`
	PostState       string   `json:"post_state"`
	Callbacks       []Event  `json:"callbacks"`
	Order           string   `json:"order"`
	NSErrorDomain   string   `json:"nserror_domain"`
	NSErrorCode     int      `json:"nserror_code"`
	UnderlyingErrno string   `json:"underlying_posix_errno"`
	Name            string   `json:"name"`
	P10             string   `json:"p10"`
	P50             string   `json:"p50"`
	P95             string   `json:"p95"`
	P99             string   `json:"p99"`
	Max             string   `json:"max"`
	RefusedDials    int      `json:"refused_dials"`
	SOSndBuf        int      `json:"so_sndbuf"`
	SORcvBuf        int      `json:"so_rcvbuf"`
	WriteAfterKill  []string `json:"write_after_guest_kill"`
	ShutWR          string   `json:"shut_wr"`
	FDCount         int      `json:"fd_count"`
	MachPortCount   int      `json:"mach_port_count"`
	PhysFootprint   int64    `json:"phys_footprint_bytes"`
	APFSFree        int64    `json:"apfs_free_bytes"`
}

// LoadHWTrace reads a hardware-schema JSONL file.
func LoadHWTrace(path string) (*HWTrace, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	tr, err := ParseHWTrace(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return tr, nil
}

// ParseHWTrace parses the hardware-schema JSONL format.
func ParseHWTrace(r io.Reader) (*HWTrace, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	var tr HWTrace
	n := 0
	sawMeta := false
	for sc.Scan() {
		n++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		var env hwEnvelope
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
			if err := validateTraceNote(env.Source, env.Note); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			tr.Source = env.Source
			tr.Note = env.Note
		case "transition":
			trn := Transition{
				PreState: env.PreState, Action: env.Action, Intermediate: env.Intermediate,
				PostState: env.PostState, Callbacks: env.Callbacks, Order: env.Order,
			}
			if trn.PreState == "" || trn.Action == "" || trn.PostState == "" || len(trn.Callbacks) == 0 {
				return nil, fmt.Errorf("line %d: transition is incomplete", n)
			}
			if !callbackStatesInOrder(trn.Callbacks, trn.Intermediate) {
				return nil, fmt.Errorf("line %d: intermediate %v not in callbacks", n, trn.Intermediate)
			}
			tr.Transitions = append(tr.Transitions, trn)
		case "rejected":
			if env.PreState == "" || env.Action == "" || env.NSErrorDomain == "" || env.NSErrorCode == 0 {
				return nil, fmt.Errorf("line %d: rejected line is incomplete", n)
			}
			tr.Rejected = append(tr.Rejected, Rejected{
				PreState: env.PreState, Action: env.Action,
				NSErrorDomain: env.NSErrorDomain, NSErrorCode: env.NSErrorCode,
				UnderlyingErrno: env.UnderlyingErrno, Name: env.Name,
			})
		case "nserror":
			if env.Phase == "" || env.NSErrorDomain == "" || env.NSErrorCode == 0 {
				return nil, fmt.Errorf("line %d: nserror is incomplete", n)
			}
			if err := knownErrno(env.UnderlyingErrno); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			tr.Errors = append(tr.Errors, NSErrorRec{
				Phase: env.Phase, NSErrorDomain: env.NSErrorDomain, NSErrorCode: env.NSErrorCode,
				UnderlyingErrno: env.UnderlyingErrno, Name: env.Name,
			})
		case "histogram":
			h, err := parseHistogram(env)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			tr.Histograms = append(tr.Histograms, h)
		case "vsock":
			if env.SOSndBuf <= 0 || env.SORcvBuf <= 0 || len(env.WriteAfterKill) == 0 || env.ShutWR == "" {
				return nil, fmt.Errorf("line %d: vsock observation is incomplete", n)
			}
			for _, name := range env.WriteAfterKill {
				if name != "EPIPE" && name != "ECONNRESET" && name != "closed_pipe" {
					return nil, fmt.Errorf("line %d: write errno %q", n, name)
				}
			}
			if env.ShutWR != "peer_read_eof" {
				return nil, fmt.Errorf("line %d: shut_wr %q", n, env.ShutWR)
			}
			tr.Vsock = &VsockObs{
				SOSndBuf: env.SOSndBuf, SORcvBuf: env.SORcvBuf,
				WriteAfterGuestKill: append([]string(nil), env.WriteAfterKill...),
				ShutWR:              env.ShutWR, Note: env.Note,
			}
		case "resources":
			if env.Phase == "" {
				return nil, fmt.Errorf("line %d: resources without phase", n)
			}
			if env.FDCount < 0 || env.MachPortCount < 0 || env.PhysFootprint < 0 || env.APFSFree < 0 {
				return nil, fmt.Errorf("line %d: negative resource count", n)
			}
			tr.Resources = append(tr.Resources, ResourceMark{
				Phase: env.Phase, FDCount: env.FDCount, MachPortCount: env.MachPortCount,
				PhysFootprintBytes: env.PhysFootprint, APFSFreeBytes: env.APFSFree, Note: env.Note,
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
	return &tr, nil
}

func validateTraceNote(source, note string) error {
	if source != "example" {
		return nil
	}
	low := strings.ToLower(note)
	if !strings.Contains(low, "placeholder") || !strings.Contains(low, "not measured") {
		return fmt.Errorf("example note %q must say it is a placeholder and not measured", note)
	}
	return nil
}

func parseHistogram(env hwEnvelope) (Histogram, error) {
	if env.Phase == "" {
		return Histogram{}, errors.New("histogram without phase")
	}
	p10, err := time.ParseDuration(env.P10)
	if err != nil {
		return Histogram{}, fmt.Errorf("p10: %w", err)
	}
	p50, err := time.ParseDuration(env.P50)
	if err != nil {
		return Histogram{}, fmt.Errorf("p50: %w", err)
	}
	p95, err := time.ParseDuration(env.P95)
	if err != nil {
		return Histogram{}, fmt.Errorf("p95: %w", err)
	}
	p99, err := time.ParseDuration(env.P99)
	if err != nil {
		return Histogram{}, fmt.Errorf("p99: %w", err)
	}
	max, err := time.ParseDuration(env.Max)
	if err != nil {
		return Histogram{}, fmt.Errorf("max: %w", err)
	}
	if p10 <= 0 || p50 < p10 || p95 < p50 || p99 < p95 || max < p99 {
		return Histogram{}, fmt.Errorf("phase %s quantiles %s %s %s %s %s", env.Phase, p10, p50, p95, p99, max)
	}
	if env.RefusedDials < 0 {
		return Histogram{}, errors.New("negative refused_dials")
	}
	return Histogram{
		Phase: env.Phase, P10: p10, P50: p50, P95: p95, P99: p99, Max: max,
		RefusedDials: env.RefusedDials,
	}, nil
}

func knownErrno(name string) error {
	switch name {
	case "", "EAGAIN", "ECONNREFUSED", "EPIPE", "ECONNRESET", "ENOBUFS", "EACCES", "EROFS":
		return nil
	default:
		return fmt.Errorf("errno %q", name)
	}
}

func callbackStatesInOrder(ev []Event, want []string) bool {
	var states []string
	for _, e := range ev {
		if e.Kind == "state_change" {
			states = append(states, e.State)
		}
	}
	i := 0
	for _, st := range states {
		if i < len(want) && st == want[i] {
			i++
		}
	}
	return i == len(want)
}

// CheckTransitions runs every allowed ordering against factory and refuses
// every rejected one. SimVZ passes when it can produce each recorded
// callback order and when it fails, with the recorded NSError, on each
// rejected pair without changing state.
func CheckTransitions(t *testing.T, factory Factory, tr *HWTrace) error {
	t.Helper()
	if factory == nil || tr == nil {
		return errors.New("nil factory or trace")
	}
	var problems []string
	for i, trn := range tr.Transitions {
		trn := trn
		t.Run(fmt.Sprintf("allow_%d_%s_%s", i, trn.PreState, trn.Action), func(t *testing.T) {
			prepare(t)
			if err := checkAllowed(t, factory, trn); err != nil {
				problems = append(problems, err.Error())
			}
		})
	}
	for i, rej := range tr.Rejected {
		rej := rej
		t.Run(fmt.Sprintf("reject_%d_%s_%s", i, rej.PreState, rej.Action), func(t *testing.T) {
			prepare(t)
			if err := checkRejected(t, factory, rej); err != nil {
				problems = append(problems, err.Error())
			}
		})
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "\n"))
}

func checkAllowed(t *testing.T, factory Factory, trn Transition) error {
	t.Helper()
	rt := factory(t, Config{Order: trn.Order})
	vm, err := rt.Create(context.Background(), specNamed(trn.PreState+"-"+trn.Action))
	if err != nil {
		return err
	}
	if err := reach(vm, trn.PreState); err != nil {
		return err
	}
	before := len(vm.Events())
	if err := doAction(t, vm, trn.Action); err != nil {
		return fmt.Errorf("%s + %s: %w", trn.PreState, trn.Action, err)
	}
	if vm.State() != trn.PostState {
		return fmt.Errorf("%s + %s post_state %s, have %s", trn.PreState, trn.Action, trn.PostState, vm.State())
	}
	got := vm.Events()
	if before > len(got) {
		return fmt.Errorf("%s + %s events shrank", trn.PreState, trn.Action)
	}
	got = got[before:]
	if !sameEvents(got, trn.Callbacks) {
		return fmt.Errorf("%s + %s events\n got %s\nwant %s", trn.PreState, trn.Action, eventsJSON(got), eventsJSON(trn.Callbacks))
	}
	if !callbackStatesInOrder(got, trn.Intermediate) {
		return fmt.Errorf("%s + %s intermediate %v missing", trn.PreState, trn.Action, trn.Intermediate)
	}
	return nil
}

func checkRejected(t *testing.T, factory Factory, rej Rejected) error {
	t.Helper()
	rt := factory(t, Config{})
	vm, err := rt.Create(context.Background(), specNamed("rej-"+rej.PreState+"-"+rej.Action))
	if err != nil {
		return err
	}
	if err := reach(vm, rej.PreState); err != nil {
		return err
	}
	before := vm.State()
	err = doAction(t, vm, rej.Action)
	if err == nil {
		return fmt.Errorf("%s + %s succeeded; trace forbids it", rej.PreState, rej.Action)
	}
	if vm.State() != before {
		return fmt.Errorf("%s + %s moved %s -> %s", rej.PreState, rej.Action, before, vm.State())
	}
	var c coder
	if !errors.As(err, &c) || c == nil {
		return fmt.Errorf("%s + %s error %v has no NSError", rej.PreState, rej.Action, err)
	}
	if c.Domain() != rej.NSErrorDomain || c.Code() != rej.NSErrorCode {
		return fmt.Errorf("%s + %s domain %s code %d, want %s %d (%v)", rej.PreState, rej.Action, c.Domain(), c.Code(), rej.NSErrorDomain, rej.NSErrorCode, err)
	}
	if rej.Name != "" && c.FrameworkName() != rej.Name {
		return fmt.Errorf("%s + %s name %s, want %s", rej.PreState, rej.Action, c.FrameworkName(), rej.Name)
	}
	return nil
}

func reach(vm VM, state string) error {
	ctx := context.Background()
	switch state {
	case "Stopped":
		if vm.State() != "Stopped" {
			return fmt.Errorf("create state %s", vm.State())
		}
		return nil
	case "Running":
		if err := vm.Start(ctx); err != nil {
			return err
		}
		if vm.State() != "Running" {
			return fmt.Errorf("after start %s", vm.State())
		}
		return nil
	case "Paused":
		if err := vm.Start(ctx); err != nil {
			return err
		}
		if err := vm.Pause(ctx); err != nil {
			return err
		}
		if vm.State() != "Paused" {
			return fmt.Errorf("after pause %s", vm.State())
		}
		return nil
	default:
		return fmt.Errorf("cannot reach %s", state)
	}
}

func doAction(t *testing.T, vm VM, action string) error {
	t.Helper()
	ctx := context.Background()
	switch action {
	case "start":
		return vm.Start(ctx)
	case "stop":
		return vm.Stop(ctx)
	case "pause":
		return vm.Pause(ctx)
	case "resume":
		return vm.Resume(ctx)
	case "save":
		return vm.Save(ctx, filepath.Join(t.TempDir(), "machine.json"))
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}
