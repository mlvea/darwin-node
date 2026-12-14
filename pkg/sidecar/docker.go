package sidecar

import (
	"context"
	"fmt"
)

// NewDocker reports that host Docker sidecars are not part of the
// run-to-completion contract. The symbol stays so the process can try
// it and fall through to sidecar.None.
func NewDocker(context.Context) (Runtime, error) {
	return nil, fmt.Errorf("host docker sidecars are not supported")
}
