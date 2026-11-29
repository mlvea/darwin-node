//go:build darwin

package config

import "testing"

func TestReadHWMemsize(t *testing.T) {
	n, err := readHWMemsize()
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("hw.memsize is 0")
	}
}
