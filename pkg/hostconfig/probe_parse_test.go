package hostconfig

import (
	"strings"
	"testing"
)

func TestParsePMSetDropsPathsAndIdentity(t *testing.T) {
	out := `
System-wide power settings:
 SleepDisabled		0
Currently in use:
 hibernatefile        /var/vm/sleepimage
 powernap             1
 disksleep            10
 sleep                0
 displaysleep         10
 womp                 1
 networkoversleep     0
`
	got := parsePMSet(out)
	if got["pmset.sleep"] != "0" || got["pmset.powernap"] != "1" || got["pmset.womp"] != "1" || got["pmset.disksleep"] != "10" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["hibernatefile"]; ok {
		t.Fatal("hibernatefile path was kept")
	}
	if strings.Contains(strings.Join(values(got), " "), "/var/vm") {
		t.Fatal("path leaked into pmset readings")
	}
}

func TestParseSysctlIgnoresIdentity(t *testing.T) {
	out := "kern.hostname: mac-mini\nkern.maxfiles: 122880\nhw.uuid: ABC\nnet.inet.ip.forwarding: 0\n"
	got := parseSysctl(out)
	if got["sysctl.kern.maxfiles"] != "122880" || got["sysctl.net.inet.ip.forwarding"] != "0" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["sysctl.kern.hostname"]; ok {
		t.Fatal("hostname was kept")
	}
	if _, ok := got["sysctl.hw.uuid"]; ok {
		t.Fatal("uuid was kept")
	}
}

func TestSysctlAllowlistHasNoIdentity(t *testing.T) {
	for _, name := range probedSysctls {
		low := strings.ToLower(name)
		for _, bad := range []string{"hostname", "uuid", "serial", "hw.model", "net.inet.ip.addr", "lladdr"} {
			if strings.Contains(low, bad) {
				t.Fatalf("%s contains %s", name, bad)
			}
		}
	}
}

func TestSoftwareUpdateAndSpotlight(t *testing.T) {
	def := `
{
    AutomaticCheckEnabled = 1;
    AutomaticDownload = 0;
    AutomaticallyInstallMacOSUpdates = 1;
    CriticalUpdateInstall = 0;
    ConfigDataInstall = 0;
    LastSuccessfulDate = 2026-01-01;
}
`
	got := parseSoftwareUpdateDefaults(def)
	if got["softwareupdate.automatic_check"] != "1" || got["softwareupdate.automatically_install_macos_updates"] != "1" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["LastSuccessfulDate"]; ok {
		t.Fatal("date key leaked")
	}
	if !autoUpdateOn(got) {
		t.Fatal("install switch should mark automatic updates on")
	}
	off := parseSoftwareUpdateDefaults("AutomaticCheckEnabled = 0;\n")
	if autoUpdateOn(off) {
		t.Fatal("check disabled is not automatic updates")
	}
	sched := parseSoftwareUpdateSchedule("Automatic checking for updates is turned on\n")
	if !autoUpdateOn(sched) {
		t.Fatal("schedule on should count")
	}

	md := "/:\n\tIndexing disabled.\n/Volumes/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE:\n\tIndexing enabled.\n"
	if parseMdutil(md) != "disabled" {
		t.Fatalf("mdutil %q", parseMdutil(md))
	}
	// The first match is "indexing disabled" before the volume UUID line's
	// enabled. A single volume that is enabled still reports enabled.
	if parseMdutil("/Volumes/secret-uuid:\n\tIndexing enabled.\n") != "enabled" {
		t.Fatal("enabled")
	}
	if strings.Contains(parseMdutil(md), "AAAAAAAA") {
		t.Fatal("volume uuid returned")
	}
}

func TestSwVers(t *testing.T) {
	if parseSwVers("15.4.1\n") != "15.4.1" {
		t.Fatal(parseSwVers("15.4.1\n"))
	}
	block := "ProductName:\tmacOS\nProductVersion:\t15.4.1\nBuildVersion:\t24E263\n"
	if parseSwVers(block) != "15.4.1" {
		t.Fatal(parseSwVers(block))
	}
}

func values(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
