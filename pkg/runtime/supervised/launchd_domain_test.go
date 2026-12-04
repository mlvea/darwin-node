package supervised

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSupervisorLaunchdDomainIsUser(t *testing.T) {
	if got := supervisorLaunchdDomain(450); got != "user/450" {
		t.Fatalf("domain %q", got)
	}
	if strings.Contains(supervisorLaunchdDomain(450), "gui") {
		t.Fatal("supervisor domain uses a GUI session")
	}
	if got := supervisorLaunchdTarget(450, "io.darwin-node.slot-0"); got != "user/450/io.darwin-node.slot-0" {
		t.Fatalf("target %q", got)
	}
}

func TestBootstrapSourceTargetsUserDomain(t *testing.T) {
	dir := sourceDir(t)
	boot, err := os.ReadFile(filepath.Join(dir, "launchd_darwin.go"))
	if err != nil {
		t.Fatal(err)
	}
	kick, err := os.ReadFile(filepath.Join(dir, "spawn_darwin.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(boot), "supervisorLaunchdDomain(os.Getuid())") {
		t.Fatal("bootstrap does not use the user domain")
	}
	if strings.Contains(string(boot), `fmt.Sprintf("gui/%d", os.Getuid())`) {
		t.Fatal("bootstrap still targets gui/<uid>")
	}
	if !strings.Contains(string(kick), "supervisorLaunchdTarget(") {
		t.Fatal("kickstart does not use the user domain")
	}
	if strings.Contains(string(kick), "gui/") {
		t.Fatal("kickstart still names a GUI domain")
	}
}

func sourceDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Dir(file)
}
