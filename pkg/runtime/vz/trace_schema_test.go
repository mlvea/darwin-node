package vz_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/runtime"
	"github.com/mlvea/darwin-node/pkg/runtime/vz"
	"github.com/mlvea/darwin-node/pkg/types"
	"github.com/mlvea/darwin-node/pkg/vzcontract"
)

func TestTraceRecorderMatchesHWSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "traces", "vz.jsonl")
	rec, err := vz.OpenTrace(path)
	if err != nil {
		t.Fatalf("OpenTrace: %v", err)
	}
	const secret = "super-secret-token"
	rec.Redact(secret)

	err = rec.Transition(vz.TraceStep{
		PreState:     "Stopped",
		Action:       "start",
		Intermediate: []string{"Starting"},
		PostState:    "Running",
		Callbacks: []vz.TraceCallback{
			{Kind: "state_change", State: "Starting"},
			{Kind: "state_change", State: "Running"},
			{Kind: "completion_handler"},
		},
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	if err := rec.Rejected("Stopped", "stop", vzcontract.DomainVZ, vzcontract.CodeInvalidVirtualMachineState, "", secret); err != nil {
		t.Fatalf("Rejected: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 0600", st.Mode().Perm())
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), secret) {
		t.Fatalf("trace contains secret:\n%s", body)
	}
	if _, err := vz.OpenTrace(path); err == nil {
		t.Fatal("second OpenTrace appended or replaced the file")
	}

	var monos []int64
	for i, line := range bytes.Split(bytes.TrimSpace(body), []byte("\n")) {
		var raw map[string]any
		if err := json.Unmarshal(line, &raw); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		n, ok := raw["mono_ns"].(float64)
		if !ok || n <= 0 {
			t.Fatalf("line %d mono_ns = %v", i+1, raw["mono_ns"])
		}
		monos = append(monos, int64(n))
	}
	for i := 1; i < len(monos); i++ {
		if monos[i] <= monos[i-1] {
			t.Fatalf("mono_ns not increasing: %v", monos)
		}
	}

	parsed, err := vzcontract.ParseHWTrace(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("ParseHWTrace: %v\n%s", err, body)
	}
	if parsed.Source != "hardware" {
		t.Fatalf("source %q", parsed.Source)
	}
	if err := vzcontract.CheckTransitions(t, scriptFactory, parsed); err != nil {
		t.Fatal(err)
	}
}

func TestNewOpensTraceAndCreateReportsOpenError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vz.jsonl")
	rt := vz.New(runtime.Options{VZTraceOut: path})
	_, err := rt.Create(context.Background(), types.VMSpec{AgentToken: "super-secret-token"})
	if err == nil {
		t.Fatal("Create succeeded")
	}
	body, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if strings.Contains(string(body), "super-secret-token") {
		t.Fatalf("trace contains secret:\n%s", body)
	}
	st, serr := os.Stat(path)
	if serr != nil {
		t.Fatal(serr)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 0600", st.Mode().Perm())
	}

	blocked := vz.New(runtime.Options{VZTraceOut: dir})
	if _, err := blocked.Create(context.Background(), types.VMSpec{}); err == nil {
		t.Fatal("Create ignored a trace path that cannot be opened")
	}
}

func scriptFactory(t *testing.T, _ vzcontract.Config) vzcontract.Runtime {
	t.Helper()
	return scriptRuntime{}
}

type scriptRuntime struct{}

func (scriptRuntime) Create(context.Context, vzcontract.Spec) (vzcontract.VM, error) {
	return &scriptVM{state: "Stopped"}, nil
}
func (scriptRuntime) Running() int                              { return 0 }
func (scriptRuntime) ArmBarrier(string)                         {}
func (scriptRuntime) WaitBarrier(context.Context, string) error { return nil }
func (scriptRuntime) ReleaseBarrier(string)                     {}
func (scriptRuntime) OrderSeed() int64                          { return 0 }
func (scriptRuntime) Now() time.Time                            { return time.Unix(0, 0) }

type scriptVM struct {
	state  string
	events []vzcontract.Event
}

func (v *scriptVM) State() string              { return v.state }
func (v *scriptVM) Events() []vzcontract.Event { return append([]vzcontract.Event(nil), v.events...) }
func (v *scriptVM) QuotaHeld() bool            { return false }

func (v *scriptVM) Start(context.Context) error {
	v.state = "Running"
	v.events = append(v.events,
		vzcontract.Event{Kind: "state_change", State: "Starting"},
		vzcontract.Event{Kind: "state_change", State: "Running"},
		vzcontract.Event{Kind: "completion_handler"},
	)
	return nil
}

func (v *scriptVM) Stop(context.Context) error {
	if v.state == "Stopped" {
		return &nsErr{
			domain: vzcontract.DomainVZ,
			code:   vzcontract.CodeInvalidVirtualMachineState,
			name:   "[redacted]",
		}
	}
	v.state = "Stopped"
	return nil
}

func (v *scriptVM) RequestStop(context.Context) error { return nil }
func (v *scriptVM) Pause(context.Context) error       { return errScript("pause") }
func (v *scriptVM) Resume(context.Context) error      { return errScript("resume") }
func (v *scriptVM) Save(context.Context, string) error {
	return errScript("save")
}
func (v *scriptVM) Restore(context.Context, string) error { return errScript("restore") }
func (v *scriptVM) Connect(context.Context) (net.Conn, error) {
	return nil, errScript("connect")
}
func (v *scriptVM) RegisterAgent(context.Context) error { return errScript("register") }
func (v *scriptVM) HostNIC() *os.File                   { return nil }
func (v *scriptVM) WriteDatagram([]byte) error          { return errScript("dgram") }
func (v *scriptVM) OnQueue(fn func()) {
	if fn != nil {
		fn()
	}
}
func (v *scriptVM) Crash() error                    { return errScript("crash") }
func (v *scriptVM) DialAgent(context.Context) error { return errScript("dial") }

type nsErr struct {
	domain string
	code   int
	name   string
}

func (e *nsErr) Error() string         { return e.name }
func (e *nsErr) Domain() string        { return e.domain }
func (e *nsErr) Code() int             { return e.code }
func (e *nsErr) FrameworkName() string { return e.name }

type scriptErr string

func errScript(op string) error   { return scriptErr(op) }
func (e scriptErr) Error() string { return string(e) }
