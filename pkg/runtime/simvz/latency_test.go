package simvz

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mlvea/darwin-node/pkg/guest"
)

func TestExampleLatencyProfileIsNotMeasured(t *testing.T) {
	p, err := LoadLatencyProfile(ExampleProfilePath())
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != "example" {
		t.Fatalf("source %q", p.Source)
	}
	if p.Measured() {
		t.Fatal("example profile must not report itself as measured")
	}
	note := strings.ToLower(p.Note)
	if !strings.Contains(note, "placeholder") || !strings.Contains(note, "not measured") {
		t.Fatalf("note %q", p.Note)
	}
	for _, phase := range []string{PhaseClonefile, PhaseStartRunning, PhaseVsockConnect, PhaseAdopt, PhaseStopStopped, PhaseStoppedXPCExit} {
		p10, p50, p95, p99, max, refused := p.Quantiles(phase)
		if p.Delay(phase) != p50 || p10 <= 0 || p50 < p10 || p95 < p50 || p99 < p95 || max < p99 {
			t.Fatalf("phase %s quantiles %s %s %s %s %s", phase, p10, p50, p95, p99, max)
		}
		if refused < 0 {
			t.Fatalf("phase %s refused %d", phase, refused)
		}
	}
	if p.RefusedDials(PhaseVsockConnect) < 1 {
		t.Fatal("vsock connect window needs at least one refused dial")
	}
}

func TestLatencyProfileRejectsInvertedQuantiles(t *testing.T) {
	const body = `{"kind":"meta","source":"example","note":"placeholder, not measured on hardware"}
{"kind":"histogram","phase":"clonefile","p10":"5ms","p50":"1ms","p95":"6ms","p99":"7ms","max":"8ms"}
{"kind":"histogram","phase":"start_running","p10":"1ms","p50":"1ms","p95":"1ms","p99":"1ms","max":"1ms"}
{"kind":"histogram","phase":"vsock_connect","p10":"1ms","p50":"1ms","p95":"1ms","p99":"1ms","max":"1ms","refused_dials":1}
{"kind":"histogram","phase":"adopt","p10":"1ms","p50":"1ms","p95":"1ms","p99":"1ms","max":"1ms"}
{"kind":"histogram","phase":"stop_stopped","p10":"1ms","p50":"1ms","p95":"1ms","p99":"1ms","max":"1ms"}
{"kind":"histogram","phase":"stopped_xpc_exit","p10":"1ms","p50":"1ms","p95":"1ms","p99":"1ms","max":"1ms"}
`
	_, err := ParseLatencyProfile(strings.NewReader(body))
	if err == nil {
		t.Fatal("inverted quantiles were accepted")
	}
}

func TestLatencyProfileReplaysDelaysRefusalsAndStopLag(t *testing.T) {
	p, err := LoadLatencyProfile(ExampleProfilePath())
	if err != nil {
		t.Fatal(err)
	}
	clk := NewManualClock()
	rt := newRT(t, Options{Clock: clk, Profile: p})
	m := mustMachine(t, rt, "lat")
	ctx := context.Background()
	before := clk.Now()
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	got := clk.Now().Sub(before)
	want := p.Delay(PhaseClonefile) + p.Delay(PhaseStartRunning)
	if got != want {
		t.Fatalf("start advanced %s, want %s", got, want)
	}
	n := p.RefusedDials(PhaseVsockConnect)
	refusedAt := clk.Now()
	for i := 0; i < n; i++ {
		conn, err := m.Connect(ctx)
		if conn != nil {
			_ = conn.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("dial %d: %v", i, err)
		}
	}
	if clk.Now().Sub(refusedAt) != 0 {
		t.Fatalf("refused dials advanced the clock by %s", clk.Now().Sub(refusedAt))
	}
	okAt := clk.Now()
	conn, err := m.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if clk.Now().Sub(okAt) != p.Delay(PhaseVsockConnect) {
		t.Fatalf("success dial advanced %s", clk.Now().Sub(okAt))
	}
	h := m.inProcessHandler()
	adoptAt := clk.Now()
	entropy := bytes.Repeat([]byte{0x11}, guest.AdoptEntropyLen)
	_, err = h.AdoptFn(ctx, guest.AdoptReq{
		PodUID:                "uid-lat",
		PodHostname:           "vm",
		HostEntropy:           entropy,
		HostWallClockUnixNano: time.Now().UnixNano(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if clk.Now().Sub(adoptAt) != p.Delay(PhaseAdopt) {
		t.Fatalf("adopt advanced %s", clk.Now().Sub(adoptAt))
	}
	stopAt := clk.Now()
	if err := m.Stop(ctx, 0); err != nil {
		t.Fatal(err)
	}
	got = clk.Now().Sub(stopAt)
	want = p.Delay(PhaseStopStopped) + p.Delay(PhaseStoppedXPCExit)
	if got != want {
		t.Fatalf("stop advanced %s, want %s", got, want)
	}
}

func TestLatencyProfileReplaysExactNSError(t *testing.T) {
	p, err := LoadLatencyProfile(ExampleProfilePath())
	if err != nil {
		t.Fatal(err)
	}
	p.ReplayErrors = true
	rt := newRT(t, Options{Clock: NewManualClock(), Profile: p})
	m := mustMachine(t, rt, "err")
	err = m.Start(context.Background())
	if err == nil {
		t.Fatal("start succeeded, catalog records a start error")
	}
	var coded interface {
		Domain() string
		Code() int
		FrameworkName() string
	}
	if !errors.As(err, &coded) || coded == nil {
		t.Fatalf("error %v has no NSError", err)
	}
	if coded.Domain() != "VZErrorDomain" || coded.Code() != 6 || coded.FrameworkName() != "VZErrorVirtualMachineLimitExceeded" {
		t.Fatalf("domain %s code %d name %s", coded.Domain(), coded.Code(), coded.FrameworkName())
	}
	if !errors.Is(err, syscall.EAGAIN) {
		t.Fatalf("underlying errno %v, want EAGAIN", err)
	}
}

func TestLatencyProfileConnectErrnoComesFromCatalog(t *testing.T) {
	p, err := LoadLatencyProfile(ExampleProfilePath())
	if err != nil {
		t.Fatal(err)
	}
	rt := newRT(t, Options{Clock: NewManualClock(), Profile: p})
	m := mustMachine(t, rt, "conn")
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = m.Connect(context.Background())
	if err == nil {
		t.Fatal("first connect succeeded inside the refusal window")
	}
	var coded interface {
		Domain() string
		Code() int
	}
	if !errors.As(err, &coded) || coded == nil {
		t.Fatalf("error %v has no NSError", err)
	}
	if coded.Domain() != "NSPOSIXErrorDomain" || coded.Code() != 61 {
		t.Fatalf("domain %s code %d", coded.Domain(), coded.Code())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("errno %v", err)
	}
}
