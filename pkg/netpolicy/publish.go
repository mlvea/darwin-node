package netpolicy

import (
	"context"
	"errors"
)

// Publisher receives snapshots from Forward. The supervised runtime
// implements it by pushing each snapshot over ctrl.sock. Per-pod
// failures return nil so one pod does not stop the stream.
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
