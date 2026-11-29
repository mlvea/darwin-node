package vz

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSerialLogConfig(t *testing.T) {
	cfg := SerialLogConfigFor(filepath.Join("/var/lib/darwin-node", "pods", "uid-1"))
	if cfg.Path != filepath.Join("/var/lib/darwin-node", "pods", "uid-1", "serial.log") {
		t.Fatalf("path %s", cfg.Path)
	}
	if cfg.Mode != 0o600 {
		t.Fatalf("mode %o, want 0600", cfg.Mode)
	}
	if cfg.MaxBytes != 16<<20 {
		t.Fatalf("max %d, want 16MiB", cfg.MaxBytes)
	}
	if cfg.Device != "VZVirtioConsoleDeviceSerialPortConfiguration" {
		t.Fatalf("device %q", cfg.Device)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSerialLogRotatesAndStaysPrivate(t *testing.T) {
	dir := t.TempDir()
	cfg := SerialLogConfigFor(dir)
	cfg.MaxBytes = 32
	log, err := OpenSerialLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	token := "agent-token-do-not-log"
	if _, err := log.Write([]byte(strings.Repeat("A", 40))); err != nil {
		t.Fatal(err)
	}
	// A host secret must not be added by the logger. Guest bytes are stored as given.
	if _, err := log.Write([]byte("boot")); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("serial.log mode %o, want 0600", fi.Mode().Perm())
	}
	cur, err := os.ReadFile(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	prev, err := os.ReadFile(cfg.Path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if len(prev) != 32 || string(prev) != strings.Repeat("A", 32) {
		t.Fatalf("rotated %q", prev)
	}
	// 40-32 = 8 of A, then "boot".
	if string(cur) != strings.Repeat("A", 8)+"boot" {
		t.Fatalf("current %q", cur)
	}
	both := string(prev) + string(cur)
	if strings.Contains(both, token) {
		t.Fatal("serial log contains a host secret it was not asked to write")
	}
	bak, err := os.Stat(cfg.Path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if bak.Mode().Perm() != 0o600 {
		t.Fatalf("rotated log mode %o, want 0600", bak.Mode().Perm())
	}
}

func TestSerialCopyWritesGuestBytes(t *testing.T) {
	dir := t.TempDir()
	cfg := SerialLogConfigFor(dir)
	log, err := OpenSerialLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hostRead, guestOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	pump := startSerialCopy(log, hostRead, guestOut, nil)
	if _, err := guestOut.Write([]byte("panic: hung boot\n")); err != nil {
		t.Fatal(err)
	}
	if err := pump.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "panic: hung boot\n" {
		t.Fatalf("serial.log %q", b)
	}
}

func TestSerialCopyCloseUnblocksWhenWriteEndStaysOpen(t *testing.T) {
	dir := t.TempDir()
	log, err := OpenSerialLog(SerialLogConfigFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	hostRead, guestOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	heldFd, err := syscall.Dup(int(guestOut.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	held := os.NewFile(uintptr(heldFd), "held-write")
	t.Cleanup(func() { _ = held.Close() })
	pump := startSerialCopy(log, hostRead, guestOut, nil)
	pump.closeWait = 30 * time.Millisecond
	start := time.Now()
	if err := pump.Close(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Close took %s while another writer held the pipe", time.Since(start))
	}
}

func TestSerialLogRejectsBadConfig(t *testing.T) {
	cfg := SerialLogConfig{}
	if err := cfg.Validate(); err == nil {
		t.Fatal("empty serial log config was accepted")
	}
}
