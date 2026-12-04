package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallServiceUserDryRun(t *testing.T) {
	cmd := exec.Command("bash", installScript(t), "--dry-run")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	text := string(out)
	for _, needle := range []string{
		"_darwinnode",
		"/usr/bin/false",
		"/var/lib/darwin-node/home",
		"IsHidden",
		"create-keychain",
		"unlock-keychain",
		"default-keychain",
		"400",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("dry-run missing %q\n%s", needle, text)
		}
	}
}

func TestInstallServiceUserRejectsUnknownArg(t *testing.T) {
	cmd := exec.Command("bash", installScript(t), "--nope")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("unknown argument was accepted:\n%s", out)
	}
}

func TestInstallServiceUserRefusesNonDarwin(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("this host can create the account")
	}
	cmd := exec.Command("bash", installScript(t))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("non-darwin install succeeded:\n%s", out)
	}
}

func installScript(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	path := filepath.Join(filepath.Dir(file), "install-service-user.sh")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	return path
}
