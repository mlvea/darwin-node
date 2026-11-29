package vzcontract

import "time"

// PhaseDeadlines is the control-plane and hypervisor budget shared by the
// lifecycle fuzzer and a hardware run.
//
// ControlPlane is wall time. A status or ctrl ping that does not return
// inside it is a deadlock, on SimVZ and on a Mac.
//
// ColdBoot and StopVM are phase budgets. SimVZ measures them on its
// virtual clock: a manual clock advances logical time inside Sleep and
// reports Wall 0, so a 90s boot fails the fuzzer without sleeping 90s.
// A hardware run uses the same numbers as wall-clock limits because the
// real clock's Wall is the identity.
type PhaseDeadlines struct {
	ControlPlane time.Duration
	ColdBoot     time.Duration
	StopVM       time.Duration
}

// DefaultPhaseDeadlines is the budget the fuzzer installs and a hardware
// replay of that fuzzer reuses. Stage percentiles in the Mac Mini gate
// are tighter; they must fit inside these outer bounds.
func DefaultPhaseDeadlines() PhaseDeadlines {
	return PhaseDeadlines{
		ControlPlane: 5 * time.Second,
		ColdBoot:     90 * time.Second,
		StopVM:       15 * time.Second,
	}
}
