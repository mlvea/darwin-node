package hostconfig

import "strings"

// invariantAllow is the host state a reconciler can put back in place.
// Identity (hostname, UUID, serial, addresses) is not on this list, and
// filterInvariants drops anything else a prober returns.
var invariantAllow = map[string]struct{}{
	"pmset.sleep":                                        {},
	"pmset.disksleep":                                    {},
	"pmset.displaysleep":                                 {},
	"pmset.womp":                                         {},
	"pmset.autorestart":                                  {},
	"pmset.powernap":                                     {},
	"pmset.hibernatemode":                                {},
	"pmset.tcpkeepalive":                                 {},
	"pmset.ttyskeepawake":                                {},
	"pmset.standby":                                      {},
	"sysctl.kern.maxfiles":                               {},
	"sysctl.kern.maxfilesperproc":                        {},
	"sysctl.kern.maxproc":                                {},
	"sysctl.net.inet.ip.forwarding":                      {},
	"sysctl.net.inet6.ip6.forwarding":                    {},
	"softwareupdate.automatic_check":                     {},
	"softwareupdate.automatic_download":                  {},
	"softwareupdate.automatically_install_macos_updates": {},
	"softwareupdate.critical_update_install":             {},
	"softwareupdate.config_data_install":                 {},
	"spotlight":                                          {},
}

// probedSysctls are read by the darwin prober. kern.osversion is
// drain-gated and is not in this list. Hostname, UUID, and addresses
// are not here.
var probedSysctls = []string{
	"kern.maxfiles",
	"kern.maxfilesperproc",
	"kern.maxproc",
	"net.inet.ip.forwarding",
	"net.inet6.ip6.forwarding",
}

var autoUpdateKeys = []string{
	"softwareupdate.automatic_check",
	"softwareupdate.automatic_download",
	"softwareupdate.automatically_install_macos_updates",
	"softwareupdate.critical_update_install",
	"softwareupdate.config_data_install",
}

func filterInvariants(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if _, ok := invariantAllow[k]; !ok {
			continue
		}
		out[k] = redactString(strings.TrimSpace(v))
	}
	return out
}

// autoUpdateOn is true when any automatic softwareupdate switch is on.
// Checking alone counts: a Mac that looks for updates can install them
// before a canary ring is promoted.
func autoUpdateOn(inv map[string]string) bool {
	for _, k := range autoUpdateKeys {
		if truthy(inv[k]) {
			return true
		}
	}
	return false
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "on", "true", "yes", "enabled":
		return true
	default:
		return false
	}
}
