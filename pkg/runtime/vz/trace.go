package vz

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const traceMetaNote = "darwin-node vz boundary recorder. mono_ns is monotonic nanoseconds since the recorder opened. Host secrets are redacted. state_change callbacks are StateChangedNotify; completion_handler is appended after those notifications. Their interleaving on hardware is not claimed by this file."

// Trace is a JSONL recorder for Virtualization.framework transitions.
// The file is mode 0600. A write error does not fail the VM operation
// that asked for the record; opening the file does fail Create.
type Trace struct {
	mu      sync.Mutex
	f       *os.File
	enc     *json.Encoder
	start   time.Time
	last    int64
	secrets []string
}

// TraceErr is the NSError catalog fields on one callback or rejected line.
type TraceErr struct {
	Domain string
	Code   int
	Name   string
	Errno  string
}

// TraceCallback is one state_change or completion_handler.
type TraceCallback struct {
	Kind  string
	State string
	Err   *TraceErr
}

// TraceStep is one allowed transition in the hardware JSONL schema.
type TraceStep struct {
	PreState     string
	Action       string
	Intermediate []string
	PostState    string
	Callbacks    []TraceCallback
}

type callbackLine struct {
	Kind  string   `json:"kind"`
	State string   `json:"state,omitempty"`
	Err   *errLine `json:"err"`
}

type errLine struct {
	Domain string `json:"domain,omitempty"`
	Code   int    `json:"code,omitempty"`
	Name   string `json:"name,omitempty"`
	Errno  string `json:"errno,omitempty"`
}

// OpenTrace creates path (and its parent) and writes the meta record.
// The file is exclusive: a second open fails so a later meta is not appended.
func OpenTrace(path string) (*Trace, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("vz trace path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("vz trace: %w", err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	tr := &Trace{f: f, enc: enc, start: time.Now()}
	if err := tr.writeMeta(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return tr, nil
}

func (t *Trace) writeMeta() error {
	rec := struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
		Note   string `json:"note"`
		Mono   int64  `json:"mono_ns"`
	}{
		Kind:   "meta",
		Source: "hardware",
		Note:   traceMetaNote,
		Mono:   t.stamp(),
	}
	return t.enc.Encode(rec)
}

// Redact registers secrets. Later records replace each one with "[redacted]".
func (t *Trace) Redact(secrets ...string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		t.secrets = append(t.secrets, s)
	}
}

// Transition appends one allowed-transition record.
func (t *Trace) Transition(step TraceStep) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	cbs := make([]callbackLine, len(step.Callbacks))
	for i, c := range step.Callbacks {
		line := callbackLine{Kind: t.scrub(c.Kind), State: t.scrub(c.State)}
		if c.Err != nil {
			line.Err = &errLine{
				Domain: t.scrub(c.Err.Domain),
				Code:   c.Err.Code,
				Name:   t.scrub(c.Err.Name),
				Errno:  t.scrub(c.Err.Errno),
			}
		}
		cbs[i] = line
	}
	rec := struct {
		Kind         string         `json:"kind"`
		PreState     string         `json:"pre_state"`
		Action       string         `json:"action"`
		Intermediate []string       `json:"intermediate,omitempty"`
		PostState    string         `json:"post_state"`
		Callbacks    []callbackLine `json:"callbacks"`
		Mono         int64          `json:"mono_ns"`
	}{
		Kind:         "transition",
		PreState:     t.scrub(step.PreState),
		Action:       t.scrub(step.Action),
		Intermediate: t.scrubAll(step.Intermediate),
		PostState:    t.scrub(step.PostState),
		Callbacks:    cbs,
		Mono:         t.stamp(),
	}
	return t.enc.Encode(rec)
}

// Rejected appends one refused (pre_state, action) record.
func (t *Trace) Rejected(pre, action, domain string, code int, errnoName, name string) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := struct {
		Kind   string `json:"kind"`
		Pre    string `json:"pre_state"`
		Action string `json:"action"`
		Domain string `json:"nserror_domain"`
		Code   int    `json:"nserror_code"`
		Errno  string `json:"underlying_posix_errno,omitempty"`
		Name   string `json:"name,omitempty"`
		Mono   int64  `json:"mono_ns"`
	}{
		Kind:   "rejected",
		Pre:    t.scrub(pre),
		Action: t.scrub(action),
		Domain: t.scrub(domain),
		Code:   code,
		Errno:  t.scrub(errnoName),
		Name:   t.scrub(name),
		Mono:   t.stamp(),
	}
	return t.enc.Encode(rec)
}

// Close closes the file. A second close is a no-op.
func (t *Trace) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f == nil {
		return nil
	}
	err := t.f.Close()
	t.f = nil
	return err
}

func (t *Trace) stamp() int64 {
	n := time.Since(t.start).Nanoseconds()
	if n <= t.last {
		n = t.last + 1
	}
	t.last = n
	return n
}

func (t *Trace) scrub(s string) string {
	for _, secret := range t.secrets {
		s = strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

func (t *Trace) scrubAll(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = t.scrub(s)
	}
	return out
}

func (r *Runtime) initTrace() {
	if r == nil {
		return
	}
	path := strings.TrimSpace(r.Opts.VZTraceOut)
	if path == "" {
		return
	}
	tr, err := OpenTrace(path)
	if err != nil {
		r.traceErr = err
		return
	}
	r.trace = tr
}

func (r *Runtime) bindTraceSecrets(token string) {
	if r == nil || r.trace == nil || token == "" {
		return
	}
	r.trace.Redact(token)
}

var posixErrnoRE = regexp.MustCompile(`NSPOSIXErrorDomain\s*(?:Code=|=)\s*(\d+)`)

// posixErrno reads an underlying NSPOSIXErrorDomain code out of an
// NSError userInfo dump. Unknown numbers are omitted so the hardware
// schema parser does not reject the line.
func posixErrno(userInfo string) string {
	m := posixErrnoRE.FindStringSubmatch(userInfo)
	if m == nil {
		return ""
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return ""
	}
	switch syscall.Errno(n) {
	case syscall.EAGAIN:
		return "EAGAIN"
	case syscall.ECONNREFUSED:
		return "ECONNREFUSED"
	case syscall.EPIPE:
		return "EPIPE"
	case syscall.ECONNRESET:
		return "ECONNRESET"
	case syscall.ENOBUFS:
		return "ENOBUFS"
	case syscall.EACCES:
		return "EACCES"
	case syscall.EROFS:
		return "EROFS"
	default:
		return ""
	}
}
