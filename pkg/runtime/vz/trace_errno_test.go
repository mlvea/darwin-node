package vz

import "testing"

func TestPOSIXErrnoFromUserInfo(t *testing.T) {
	info := `Error Domain=NSPOSIXErrorDomain Code=32 "Broken pipe"`
	if got := posixErrno(info); got != "EPIPE" {
		t.Fatalf("errno %q", got)
	}
	if got := posixErrno("{NSPOSIXErrorDomain = 13;}"); got != "EACCES" {
		t.Fatalf("errno %q", got)
	}
	if got := posixErrno("no posix here"); got != "" {
		t.Fatalf("errno %q", got)
	}
	if got := posixErrno("NSPOSIXErrorDomain Code=1"); got != "" {
		t.Fatalf("unknown errno %q", got)
	}
}
