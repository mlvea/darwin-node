package vzcontract

import (
	"strings"
	"testing"
)

func TestExampleHWTraceSchema(t *testing.T) {
	tr, err := LoadHWTrace(ExampleHWTracePath())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Source != "example" {
		t.Fatalf("source %q", tr.Source)
	}
	note := strings.ToLower(tr.Note)
	if !strings.Contains(note, "placeholder") || !strings.Contains(note, "not measured") {
		t.Fatalf("note %q", tr.Note)
	}
	if len(tr.Transitions) < 4 {
		t.Fatalf("transitions %d", len(tr.Transitions))
	}
	if len(tr.Rejected) < 3 {
		t.Fatalf("rejected %d", len(tr.Rejected))
	}
	if len(tr.Errors) == 0 || len(tr.Histograms) < 6 {
		t.Fatalf("errors %d histograms %d", len(tr.Errors), len(tr.Histograms))
	}
	for _, rec := range tr.Errors {
		if rec.Phase == "" || rec.NSErrorDomain == "" || rec.NSErrorCode == 0 || rec.Name == "" || rec.UnderlyingErrno == "" {
			t.Fatalf("nserror catalog entry %+v", rec)
		}
	}
	var refused int
	for _, h := range tr.Histograms {
		if h.Phase == "" || h.P10 <= 0 || h.P50 < h.P10 || h.P95 < h.P50 || h.P99 < h.P95 || h.Max < h.P99 || h.RefusedDials < 0 {
			t.Fatalf("histogram %+v", h)
		}
		refused += h.RefusedDials
	}
	if refused < 1 {
		t.Fatal("vsock histogram should record refused dials")
	}
	if tr.Vsock == nil || tr.Vsock.SOSndBuf <= 0 || tr.Vsock.SORcvBuf <= 0 {
		t.Fatalf("vsock %+v", tr.Vsock)
	}
	if len(tr.Vsock.WriteAfterGuestKill) == 0 || tr.Vsock.ShutWR == "" {
		t.Fatalf("vsock observation %+v", tr.Vsock)
	}
	if !strings.Contains(strings.ToLower(tr.Vsock.Note), "not measured") {
		t.Fatalf("vsock note %q", tr.Vsock.Note)
	}
	if len(tr.Resources) == 0 {
		t.Fatal("no resource high-water marks")
	}
	for _, res := range tr.Resources {
		if res.Phase == "" || res.FDCount < 0 || res.MachPortCount < 0 || res.PhysFootprintBytes < 0 || res.APFSFreeBytes < 0 {
			t.Fatalf("negative resource %+v", res)
		}
		if tr.Source == "example" && !strings.Contains(strings.ToLower(res.Note), "placeholder") {
			t.Fatalf("resource note %q", res.Note)
		}
	}
	seen := map[string]bool{}
	for _, trn := range tr.Transitions {
		if trn.PreState == "" || trn.Action == "" || trn.PostState == "" || len(trn.Callbacks) == 0 {
			t.Fatalf("incomplete transition %+v", trn)
		}
		seen[trn.PreState+" "+trn.Action] = true
		var states []string
		var sawCompletion, sawState bool
		for _, ev := range trn.Callbacks {
			switch ev.Kind {
			case "state_change":
				sawState = true
				states = append(states, ev.State)
			case "completion_handler":
				sawCompletion = true
			case "delegate_guest_did_stop":
			default:
				t.Fatalf("kind %q", ev.Kind)
			}
		}
		if !sawState || !sawCompletion {
			t.Fatalf("callback order missing state or completion: %+v", trn.Callbacks)
		}
		if !containsInOrder(states, trn.Intermediate) {
			t.Fatalf("intermediate %v not in %v", trn.Intermediate, states)
		}
	}
	if !seen["Stopped start"] || !seen["Running stop"] {
		t.Fatalf("missing core transitions: %v", seen)
	}
	for _, rej := range tr.Rejected {
		if rej.PreState == "" || rej.Action == "" || rej.NSErrorDomain == "" || rej.NSErrorCode == 0 || rej.Name == "" {
			t.Fatalf("rejected without NSError %+v", rej)
		}
		if rej.UnderlyingErrno != "" {
			t.Fatalf("example rejected line carries errno %s; state errors do not", rej.UnderlyingErrno)
		}
	}
}

func TestHWTraceRejectsNegativeResources(t *testing.T) {
	const body = `{"kind":"meta","source":"example","note":"placeholder, not measured on hardware"}
{"kind":"resources","phase":"running","fd_count":-1,"mach_port_count":0,"phys_footprint_bytes":0,"apfs_free_bytes":0}
`
	_, err := ParseHWTrace(strings.NewReader(body))
	if err == nil {
		t.Fatal("negative fd_count accepted")
	}
}

func containsInOrder(states, want []string) bool {
	i := 0
	for _, st := range states {
		if i < len(want) && st == want[i] {
			i++
		}
	}
	return i == len(want)
}
