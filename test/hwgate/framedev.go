package hwgate

import "time"

// FrameDevice sends and receives Ethernet frames on one guest NIC.
// The node agent does not use it. The guest probe does.
type FrameDevice interface {
	Send(frame []byte) error
	Recv(timeout time.Duration) ([]byte, error)
	Close() error
}
