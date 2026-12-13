package delivery

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// RenewFunc renews every claim a batch still holds and reports whether the
// claim is still this worker's. It is called with the time of the renewal.
type RenewFunc func(ctx context.Context, now time.Time) (held bool, err error)

// LeaseConfig sets up a Lease.
type LeaseConfig struct {
	// Lease is how long a claim lasts without a renewal; the claim query
	// treats an older claim as abandoned.
	Lease time.Duration
	// Every is how often the claim is renewed. Zero means Lease/3, which
	// rides out two failed renewals.
	Every time.Duration
	// Now is the clock the claim times are written with. Nil is time.Now.
	Now func() time.Time
	// Renew renews the claim.
	Renew RenewFunc
	// Name labels log lines.
	Name string
}

// Lease is a claim kept alive while its batch is worked on.
type Lease struct {
	cfg     LeaseConfig
	renewed atomic.Int64 // UnixNano of the claim or its last renewal
	lost    atomic.Bool
	stop    chan struct{}
	done    chan struct{}
}

// HoldLease starts keeping a claim made at claimedAt alive. Call Stop when
// the batch is done; it waits for the renewing goroutine to end.
func HoldLease(ctx context.Context, claimedAt time.Time, cfg LeaseConfig) *Lease {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Every <= 0 {
		cfg.Every = cfg.Lease / 3
	}
	l := &Lease{cfg: cfg, stop: make(chan struct{}), done: make(chan struct{})}
	l.renewed.Store(claimedAt.UnixNano())
	go l.run(context.WithoutCancel(ctx))
	return l
}

func (l *Lease) run(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.cfg.Every)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
		}
		l.Renew(ctx)
	}
}

// Renew renews the claim now. The ticker calls it; tests may too.
func (l *Lease) Renew(ctx context.Context) {
	if l.lost.Load() {
		return
	}
	now := l.cfg.Now()
	rctx, cancel := context.WithTimeout(ctx, max(l.cfg.Every/2, time.Second))
	held, err := l.cfg.Renew(rctx, now)
	cancel()
	switch {
	case err != nil:
		// Unsure: keep the old renewal time, so Valid turns false once
		// it is too old to rely on.
		slog.Warn(l.cfg.Name+": could not renew a batch's claim", "error", err)
	case !held:
		slog.Warn(l.cfg.Name + ": a batch's claim was taken over; its remaining items are left to the new owner")
		l.lost.Store(true)
	default:
		l.renewed.Store(now.UnixNano())
	}
}

// Valid reports whether an item of the batch may still be sent: the claim
// was renewed recently enough that nobody else can have taken it, with a
// quarter of the lease to spare for the send itself.
func (l *Lease) Valid() bool {
	if l.lost.Load() {
		return false
	}
	age := l.cfg.Now().Sub(time.Unix(0, l.renewed.Load()))
	return age < l.cfg.Lease-l.cfg.Lease/4
}

// Stop ends the renewals and waits for them.
func (l *Lease) Stop() {
	close(l.stop)
	<-l.done
}
