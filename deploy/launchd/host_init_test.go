package launchd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHostInitPlistIsOneShotRoot(t *testing.T) {
	text := string(readLaunchd(t, "io.darwin-node.host-init.plist"))
	if got := plistString(text, "UserName"); got != "root" {
		t.Fatalf("UserName %q", got)
	}
	if got := plistString(text, "GroupName"); got != "wheel" {
		t.Fatalf("GroupName %q", got)
	}
	if !plistBool(text, "RunAtLoad") {
		t.Fatal("RunAtLoad must be true")
	}
	if plistBool(text, "KeepAlive") {
		t.Fatal("KeepAlive must be false so the root job exits")
	}
	if !strings.Contains(text, "/usr/local/libexec/darwin-node-host-init") {
		t.Fatal("host-init program path missing")
	}
	if !strings.Contains(text, "DARWIN_NODE_NETWORK_MODE") || !strings.Contains(text, ">nat<") {
		t.Fatal("host-init must default the pf load to nat mode")
	}
}

func TestHostInitCreatesServiceDirsAndLoadsAnchor(t *testing.T) {
	prefix := t.TempDir()
	bin := t.TempDir()
	anchor := filepath.Join(t.TempDir(), "darwin-node")
	if err := os.WriteFile(anchor, []byte("# anchor\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pfLog := filepath.Join(t.TempDir(), "pfctl.log")
	sysLog := filepath.Join(t.TempDir(), "sysctl.log")
	pmLog := filepath.Join(t.TempDir(), "pmset.log")
	writeFake(t, bin, "pfctl", "#!/bin/sh\nprintf '%s\n' \"$*\" >> \"$PFCTL_LOG\"\n")
	writeFake(t, bin, "sysctl", "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then echo 1024; exit 0; fi\nprintf '%s\n' \"$*\" >> \"$SYSCTL_LOG\"\n")
	writeFake(t, bin, "pmset", "#!/bin/sh\nprintf '%s\n' \"$*\" >> \"$PMSET_LOG\"\n")
	env := hostInitEnv(t, prefix, anchor, pfLog, sysLog, pmLog, bin, "nat")
	if out, err := runHostInit(env); err != nil {
		t.Fatalf("first run: %v\n%s", err, out)
	}
	for _, dir := range []string{
		filepath.Join(prefix, "var", "run", "darwin-node"),
		filepath.Join(prefix, "var", "lib", "darwin-node"),
	} {
		fi, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			t.Fatalf("%s is not a real directory", dir)
		}
		if fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode %o", dir, fi.Mode().Perm())
		}
	}
	pf, err := os.ReadFile(pfLog)
	if err != nil || !strings.Contains(string(pf), "com.apple/darwin-node") || !strings.Contains(string(pf), anchor) {
		t.Fatalf("pfctl log %q err %v", pf, err)
	}
	sys, err := os.ReadFile(sysLog)
	if err != nil || !strings.Contains(string(sys), "kern.maxfiles=65536") || !strings.Contains(string(sys), "kern.maxfilesperproc=65536") {
		t.Fatalf("sysctl log %q err %v", sys, err)
	}
	pm, err := os.ReadFile(pmLog)
	if err != nil || !strings.Contains(string(pm), "-a sleep 0") {
		t.Fatalf("pmset log %q err %v", pm, err)
	}
	if out, err := runHostInit(env); err != nil {
		t.Fatalf("second run: %v\n%s", err, out)
	}
}

func TestHostInitRejectsSymlinkedDir(t *testing.T) {
	prefix := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "canary")
	if err := os.WriteFile(canary, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	runParent := filepath.Join(prefix, "var", "run")
	if err := os.MkdirAll(runParent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(runParent, "darwin-node")); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeFake(t, bin, "pfctl", "#!/bin/sh\necho called > \"$PFCTL_LOG\"\n")
	writeFake(t, bin, "sysctl", "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then echo 65536; exit 0; fi\n")
	writeFake(t, bin, "pmset", "#!/bin/sh\nexit 0\n")
	env := hostInitEnv(t, prefix, filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "pf"), filepath.Join(t.TempDir(), "sys"), filepath.Join(t.TempDir(), "pm"), bin, "nat")
	out, err := runHostInit(env)
	if err == nil {
		t.Fatalf("symlink directory was accepted:\n%s", out)
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("canary %q err %v", got, rerr)
	}
	fi, lerr := os.Lstat(filepath.Join(runParent, "darwin-node"))
	if lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
}

func TestHostInitRejectsLooseMode(t *testing.T) {
	prefix := t.TempDir()
	dir := filepath.Join(prefix, "var", "run", "darwin-node")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeFake(t, bin, "pfctl", "#!/bin/sh\nexit 0\n")
	writeFake(t, bin, "sysctl", "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then echo 65536; exit 0; fi\n")
	writeFake(t, bin, "pmset", "#!/bin/sh\nexit 0\n")
	env := hostInitEnv(t, prefix, filepath.Join(t.TempDir(), "anchor"), filepath.Join(t.TempDir(), "pf"), filepath.Join(t.TempDir(), "sys"), filepath.Join(t.TempDir(), "pm"), bin, "nat")
	out, err := runHostInit(env)
	if err == nil {
		t.Fatalf("mode 0755 was accepted:\n%s", out)
	}
	fi, lerr := os.Lstat(dir)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode changed to %o", fi.Mode().Perm())
	}
}

func TestHostInitSkipsPFWhenNotNAT(t *testing.T) {
	prefix := t.TempDir()
	bin := t.TempDir()
	pfLog := filepath.Join(t.TempDir(), "pfctl.log")
	writeFake(t, bin, "pfctl", "#!/bin/sh\necho called > \"$PFCTL_LOG\"\n")
	writeFake(t, bin, "sysctl", "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then echo 65536; exit 0; fi\n")
	writeFake(t, bin, "pmset", "#!/bin/sh\nexit 0\n")
	env := hostInitEnv(t, prefix, filepath.Join(t.TempDir(), "anchor"), pfLog, filepath.Join(t.TempDir(), "sys"), filepath.Join(t.TempDir(), "pm"), bin, "bridged")
	if out, err := runHostInit(env); err != nil {
		t.Fatalf("bridged: %v\n%s", err, out)
	}
	if _, err := os.Lstat(pfLog); !os.IsNotExist(err) {
		t.Fatalf("pfctl ran for bridged mode: %v", err)
	}
}

func TestHostInitRejectsAnchorSymlink(t *testing.T) {
	prefix := t.TempDir()
	real := filepath.Join(t.TempDir(), "real")
	if err := os.WriteFile(real, []byte("#\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "anchor")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	pfLog := filepath.Join(t.TempDir(), "pfctl.log")
	writeFake(t, bin, "pfctl", "#!/bin/sh\necho called > \"$PFCTL_LOG\"\n")
	writeFake(t, bin, "sysctl", "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then echo 65536; exit 0; fi\n")
	writeFake(t, bin, "pmset", "#!/bin/sh\nexit 0\n")
	env := hostInitEnv(t, prefix, link, pfLog, filepath.Join(t.TempDir(), "sys"), filepath.Join(t.TempDir(), "pm"), bin, "nat")
	out, err := runHostInit(env)
	if err == nil {
		t.Fatalf("symlink anchor was loaded:\n%s", out)
	}
	if _, statErr := os.Lstat(pfLog); !os.IsNotExist(statErr) {
		t.Fatal("pfctl ran on a symlink anchor")
	}
}

func hostInitEnv(t *testing.T, prefix, anchor, pfLog, sysLog, pmLog, bin, mode string) []string {
	t.Helper()
	return []string{
		"DARWIN_NODE_HOST_INIT_PREFIX=" + prefix,
		"DARWIN_NODE_SERVICE_USER=" + mustOut(t, "id", "-un"),
		"DARWIN_NODE_SERVICE_GROUP=" + mustOut(t, "id", "-gn"),
		"DARWIN_NODE_PF_ANCHOR=" + anchor,
		"DARWIN_NODE_NETWORK_MODE=" + mode,
		"PFCTL_LOG=" + pfLog,
		"SYSCTL_LOG=" + sysLog,
		"PMSET_LOG=" + pmLog,
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
	}
}

func runHostInit(env []string) ([]byte, error) {
	cmd := exec.Command("bash", hostInitScript())
	cmd.Env = env
	return cmd.CombinedOutput()
}

func hostInitScript() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	return filepath.Join(filepath.Dir(file), "darwin-node-host-init.sh")
}

func readLaunchd(t *testing.T, name string) []byte {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFake(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustOut(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
