package netpolicy

import (
	"context"
	"errors"
)

// Publisher is the seam a later batch will implement over ctrl.sock.
// Nothing in this process calls it.
type Publisher interface {
	Publish(ctx context.Context, snap Snapshot) error
}

// Forward copies snapshots to pub until ctx is done or the channel
// closes. A nil publisher is an error.
func Forward(ctx context.Context, snaps <-chan Snapshot, pub Publisher) error {
	if pub == nil {
		return errors.New("netpolicy: nil publisher")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case snap, ok := <-snaps:
			if !ok {
				return nil
			}
			if err := pub.Publish(ctx, snap); err != nil {
				return err
			}
		}
	}
}
