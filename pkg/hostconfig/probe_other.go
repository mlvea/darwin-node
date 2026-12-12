//go:build !darwin

package hostconfig

import "context"

// NewOSProber is the Linux and test stand-in. It does not shell out.
// Real pmset, sysctl, softwareupdate, and mdutil readings are
// hardware-pending and come from the darwin build of this function.
func NewOSProber() Prober { return unavailableProber{} }

type unavailableProber struct{}

func (unavailableProber) Probe(context.Context) (Probe, error) {
	return Probe{Invariants: map[string]string{}}, nil
}
