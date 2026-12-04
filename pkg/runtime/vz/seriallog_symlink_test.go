package vz

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenSerialLogDoesNotAppendThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	canary := filepath.Join(outside, "serial.log")
	if err := os.WriteFile(canary, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, serialLogName)
	if err := os.Symlink(canary, logPath); err != nil {
		t.Fatal(err)
	}
	log, err := OpenSerialLog(SerialLogConfig{
		Path:     logPath,
		Mode:     0o600,
		MaxBytes: SerialLogMaxBytes,
		Device:   virtioSerialDevice,
	})
	if log != nil {
		_, _ = log.Write([]byte("pwned"))
		_ = log.Close()
	}
	got, rerr := os.ReadFile(canary)
	if rerr != nil || string(got) != "original" {
		t.Fatalf("serial log followed a symlink: %q err %v open %v", got, rerr, err)
	}
}
