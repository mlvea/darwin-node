//go:build linux

package supervisor

import "testing"

func TestParseBtime(t *testing.T) {
	sec, err := parseBtime([]byte("cpu 1 2 3\nbtime 1700000042\nintr 9\n"))
	if err != nil {
		t.Fatal(err)
	}
	if sec != 1700000042 {
		t.Fatalf("btime %d", sec)
	}
	if _, err := parseBtime([]byte("cpu 1\n")); err == nil {
		t.Fatal("missing btime returned nil")
	}
}
