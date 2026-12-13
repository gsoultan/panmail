package delivery

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestLeaseStaysValidWhileRenewalsSucceed(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	var renewals atomic.Int32
	l := HoldLease(context.Background(), clk.now(), LeaseConfig{
		Lease: 2 * time.Minute, Every: time.Hour, Now: clk.now,
		Renew: func(context.Context, time.Time) (bool, error) { renewals.Add(1); return true, nil },
	})
	defer l.Stop()
	for range 10 {
		clk.add(40 * time.Second)
		l.Renew(context.Background())
		if !l.Valid() {
			t.Fatal("a renewed lease must stay valid")
		}
	}
	if renewals.Load() != 10 {
		t.Fatalf("renewals = %d", renewals.Load())
	}
}

func TestLeaseTurnsInvalidWhenTheDatabaseStopsAnswering(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	l := HoldLease(context.Background(), clk.now(), LeaseConfig{
		Lease: 2 * time.Minute, Every: time.Hour, Now: clk.now,
		Renew: func(context.Context, time.Time) (bool, error) { return false, errors.New("connection refused") },
	})
	defer l.Stop()
	clk.add(80 * time.Second)
	l.Renew(context.Background())
	if !l.Valid() {
		t.Fatal("80s into a 2m lease is still safe")
	}
	clk.add(15 * time.Second) // 95s > 90s: inside the last quarter
	l.Renew(context.Background())
	if l.Valid() {
		t.Fatal("a lease that could not be renewed must not be relied on near its end")
	}
}

func TestLeaseTakenOverIsNeverValidAgain(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	held := atomic.Bool{}
	l := HoldLease(context.Background(), clk.now(), LeaseConfig{
		Lease: 2 * time.Minute, Every: time.Hour, Now: clk.now,
		Renew: func(context.Context, time.Time) (bool, error) { return held.Load(), nil },
	})
	defer l.Stop()
	l.Renew(context.Background())
	if l.Valid() {
		t.Fatal("a claim another worker took must not be valid")
	}
	held.Store(true)
	l.Renew(context.Background())
	if l.Valid() {
		t.Fatal("a lost claim stays lost")
	}
}

func TestLeaseRenewsOnItsOwnAndStops(t *testing.T) {
	var renewals atomic.Int32
	l := HoldLease(context.Background(), time.Now(), LeaseConfig{
		Lease: time.Minute, Every: 5 * time.Millisecond,
		Renew: func(context.Context, time.Time) (bool, error) { renewals.Add(1); return true, nil },
	})
	deadline := time.Now().Add(2 * time.Second)
	for renewals.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	l.Stop()
	n := renewals.Load()
	if n < 3 {
		t.Fatalf("renewals = %d", n)
	}
	time.Sleep(20 * time.Millisecond)
	if renewals.Load() != n {
		t.Fatal("renewals went on after Stop")
	}
}

func TestPersistRidesOutABlip(t *testing.T) {
	var calls int
	ok, err := Persist(context.Background(), func(context.Context) (bool, error) {
		calls++
		if calls < 3 {
			return false, errors.New("driver: bad connection")
		}
		return true, nil
	})
	if !ok || err != nil || calls != 3 {
		t.Fatalf("ok=%v err=%v calls=%d", ok, err, calls)
	}
}

func TestPersistGivesUpAndSaysSo(t *testing.T) {
	var calls int
	_, err := Persist(context.Background(), func(context.Context) (bool, error) {
		calls++
		return false, errors.New("down")
	})
	if err == nil || calls != len(persistBackoff)+1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestPersistDoesNotRetryALostClaim(t *testing.T) {
	var calls int
	ok, err := Persist(context.Background(), func(context.Context) (bool, error) { calls++; return false, nil })
	if ok || err != nil || calls != 1 {
		t.Fatalf("ok=%v err=%v calls=%d", ok, err, calls)
	}
}

func TestPersistWritesDuringShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ok, err := Persist(ctx, func(c context.Context) (bool, error) { return c.Err() == nil, c.Err() })
	if !ok || err != nil {
		t.Fatalf("a cancelled caller must still get its write: ok=%v err=%v", ok, err)
	}
}

func TestGuardTurnsAPanicIntoAnError(t *testing.T) {
	err := Guard(func() {
		var m map[string]int
		m["x"] = 1
	})
	var pe *PanicError
	if !errors.As(err, &pe) || len(pe.Stack) == 0 {
		t.Fatalf("err = %v", err)
	}
	if Guard(func() {}) != nil {
		t.Fatal("no panic, no error")
	}
}
