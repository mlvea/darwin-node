package main

import (
	"os"

	"github.com/mlvea/darwin-node/test/hwgate"
)

func main() {
	os.Exit(hwgate.GuestProbeMain(os.Args[1:]))
}
