package supervisor

import "context"

type rebootCtxKey struct{}

type rebootCtx struct {
	uids map[string]struct{}
}

// WithRebootedPods marks pod UIDs whose started ledger was written on a
// different host boot. Recover uses the set to avoid dialing those slots.
func WithRebootedPods(ctx context.Context, uids []string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	set := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if uid != "" {
			set[uid] = struct{}{}
		}
	}
	return context.WithValue(ctx, rebootCtxKey{}, rebootCtx{uids: set})
}

// PodRebooted reports whether uid was listed by WithRebootedPods.
func PodRebooted(ctx context.Context, uid string) bool {
	if ctx == nil || uid == "" {
		return false
	}
	v, ok := ctx.Value(rebootCtxKey{}).(rebootCtx)
	if !ok {
		return false
	}
	_, ok = v.uids[uid]
	return ok
}
