package delivery

import (
	"context"
	"time"
)

// persistBackoff is the wait before each retry of a bookkeeping write. The
// whole schedule is short: it covers a failover or a dropped connection,
// not an outage, which the claim's lease covers instead.
var persistBackoff = [...]time.Duration{50 * time.Millisecond, 250 * time.Millisecond, time.Second}

// persistTimeout bounds one try.
const persistTimeout = 5 * time.Second

// Persist runs a bookkeeping write until it succeeds or the retries run
// out, and returns its last result. It runs under ctx's values but not its
// cancellation: a result the provider gave must be written even while the
// worker is shutting down. fn reports (false, nil) when the write found its
// claim gone; that is an answer, not a failure, and is not retried.
func Persist(ctx context.Context, fn func(context.Context) (bool, error)) (bool, error) {
	// The first try runs on ctx itself while it is live: that is the
	// common case, and it costs nothing over calling fn directly. Only a
	// failed try, or a caller already shutting down, pays for a detached
	// context with its own deadline.
	var (
		ok    bool
		err   error
		first int
	)
	if ctx.Err() == nil {
		if ok, err = fn(ctx); err == nil {
			return ok, nil
		}
		first = 1
	}
	base := context.WithoutCancel(ctx)
	for i := first; ; i++ {
		if i > 0 {
			time.Sleep(persistBackoff[i-1])
		}
		tctx, cancel := context.WithTimeout(base, persistTimeout)
		ok, err = fn(tctx)
		cancel()
		if err == nil || i == len(persistBackoff) {
			return ok, err
		}
	}
}

// PersistErr is Persist for a write that has no claim to lose.
func PersistErr(ctx context.Context, fn func(context.Context) error) error {
	_, err := Persist(ctx, func(c context.Context) (bool, error) { return true, fn(c) })
	return err
}
