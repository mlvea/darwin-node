package hostconfig

import (
	"strings"
)

// pmsetAllow is the subset of `pmset -g` kept in the fingerprint.
// hibernatefile and other paths are dropped.
var pmsetAllow = map[string]string{
	"sleep":         "pmset.sleep",
	"disksleep":     "pmset.disksleep",
	"displaysleep":  "pmset.displaysleep",
	"womp":          "pmset.womp",
	"autorestart":   "pmset.autorestart",
	"powernap":      "pmset.powernap",
	"hibernatemode": "pmset.hibernatemode",
	"tcpkeepalive":  "pmset.tcpkeepalive",
	"ttyskeepawake": "pmset.ttyskeepawake",
	"standby":       "pmset.standby",
}

// parsePMSet reads `pmset -g` text. Keys outside pmsetAllow are ignored,
// including hibernatefile, so a per-host path cannot enter the hash.
func parsePMSet(out string) map[string]string {
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key, ok := pmsetAllow[strings.ToLower(fields[0])]
		if !ok {
			continue
		}
		got[key] = fields[1]
	}
	return got
}

// parseSysctl reads `sysctl` lines of the form "name: value". Names that
// are not in probedSysctls are ignored.
func parseSysctl(out string) map[string]string {
	want := map[string]struct{}{}
	for _, name := range probedSysctls {
		want[name] = struct{}{}
	}
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if _, keep := want[name]; !keep {
			continue
		}
		got["sysctl."+name] = strings.TrimSpace(val)
	}
	return got
}

// parseSoftwareUpdateDefaults reads `defaults read` output for
// /Library/Preferences/com.apple.SoftwareUpdate.
func parseSoftwareUpdateDefaults(out string) map[string]string {
	keys := map[string]string{
		"AutomaticCheckEnabled":            "softwareupdate.automatic_check",
		"AutomaticDownload":                "softwareupdate.automatic_download",
		"AutomaticallyInstallMacOSUpdates": "softwareupdate.automatically_install_macos_updates",
		"CriticalUpdateInstall":            "softwareupdate.critical_update_install",
		"ConfigDataInstall":                "softwareupdate.config_data_install",
	}
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSuffix(line, ";")
		name, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, keep := keys[strings.TrimSpace(name)]
		if !keep {
			continue
		}
		got[key] = strings.TrimSpace(val)
	}
	return got
}

// parseSoftwareUpdateSchedule reads `softwareupdate --schedule`.
// "turned on" sets automatic_check. It does not invent the other switches.
func parseSoftwareUpdateSchedule(out string) map[string]string {
	low := strings.ToLower(out)
	if strings.Contains(low, "automatic check") && strings.Contains(low, "turned on") {
		return map[string]string{"softwareupdate.automatic_check": "on"}
	}
	if strings.Contains(low, "automatic check") && strings.Contains(low, "turned off") {
		return map[string]string{"softwareupdate.automatic_check": "off"}
	}
	return map[string]string{}
}

// parseMdutil reduces the first `mdutil -s` indexing line to enabled,
// disabled, or unknown. Later volumes are ignored so a disk UUID on a
// second volume cannot flip the reading or enter the fingerprint.
func parseMdutil(out string) string {
	for _, line := range strings.Split(out, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		switch {
		case strings.Contains(low, "indexing enabled"):
			return "enabled"
		case strings.Contains(low, "indexing disabled"):
			return "disabled"
		}
	}
	return "unknown"
}

// parseSwVers reads `sw_vers -productVersion`, or a full `sw_vers` block.
func parseSwVers(out string) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return ""
	}
	if !strings.Contains(out, ":") {
		return strings.Fields(out)[0]
	}
	for _, line := range strings.Split(out, "\n") {
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(name), "ProductVersion") {
			return strings.TrimSpace(val)
		}
	}
	return ""
}
