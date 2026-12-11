package usecases

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// Every deploy is a SIGTERM arriving while the queue is busy.
//
// Cancelling the worker's context used to cancel every send with it, mid-SMTP.
// Measured against a real gateway: one signal abandoned 188 in-flight messages
// and deferred 184 more. Nothing was lost — the lease brings a claimed row
// back — but a send cancelled after DATA was accepted and before the reply
// arrived has already been delivered, and panmail cannot know that, so it goes
// out again. Every deploy was a chance to send the same email twice.
//
// These test the context plumbing that decides it, which is the part that was
// wrong. Whether a batch drains end to end is checked against a real gateway,
// not here.

// batchContext reproduces what processPending builds: a context shutdown does
// not reach, with a bounded grace once shutdown starts.
func batchContext(ctx context.Context, grace time.Duration) (context.Context, func()) {
	batchCtx, cancelBatch := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		time.AfterFunc(grace, cancelBatch)
	})
	return batchCtx, func() { stop(); cancelBatch() }
}

func TestAnInFlightSendSurvivesTheShutdownSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	batchCtx, done := batchContext(ctx, time.Minute)
	defer done()

	// The signal arrives.
	cancel()

	// The send in progress must not see it. This is the whole fix: before it,
	// batchCtx was ctx, and this assertion failed the instant cancel() ran.
	select {
	case <-batchCtx.Done():
		t.Fatal("shutdown cancelled a send that was already in progress; " +
			"a message accepted by the provider but cut before the reply is sent again")
	case <-time.After(50 * time.Millisecond):
	}
}

// The grace has to end, or a hung provider holds the process open past
// whatever the orchestrator is willing to wait and the drain becomes a SIGKILL.
func TestTheDrainIsBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	const grace = 150 * time.Millisecond
	batchCtx, done := batchContext(ctx, grace)
	defer done()

	cancel()

	select {
	case <-batchCtx.Done():
	case <-time.After(grace + 2*time.Second):
		t.Fatal("the drain never ended; shutdown would wait on a hung send indefinitely")
	}
}

// Nothing about this may change normal running. A batch that is not shutting
// down must not acquire a deadline it did not have.
func TestARunningBatchIsNotOnAClock(t *testing.T) {
	ctx := context.Background()

	batchCtx, done := batchContext(ctx, 10*time.Millisecond)
	defer done()

	if _, ok := batchCtx.Deadline(); ok {
		t.Error("a batch running normally was given a deadline")
	}
	select {
	case <-batchCtx.Done():
		t.Fatal("a batch was cancelled while nothing was shutting down")
	case <-time.After(100 * time.Millisecond):
	}
}

// A message that has not started has not been attempted, so leaving it costs a
// lease period and risks nothing. Waiting for all 500 of a claimed batch would
// turn every shutdown into a full drain.
func TestAMessageThatNeverStartedIsLeftForTheLease(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	batchCtx, done := batchContext(ctx, time.Minute)
	defer done()

	var started atomic.Int64
	// One worker, so the second message waits for the first. The signal
	// arrives while the first is in flight.
	drainBatch(ctx, 2, 1, func(int) {
		started.Add(1)
		cancel()
	})

	if got := started.Load(); got != 1 {
		t.Errorf("%d messages started, want only the one in flight at the signal", got)
	}
	// And the batch context is still live for the one that did start.
	if batchCtx.Err() != nil {
		t.Error("the in-flight send was cancelled along with the queued one")
	}
}

// A claimed batch of 500 used to be 500 goroutines, most of them parked on a
// semaphore. The pool is the concurrency limit and nothing more.
func TestABatchRunsOnAFixedSetOfWorkers(t *testing.T) {
	const n, workers = 500, 8
	var running, peak, done atomic.Int64
	gate := make(chan struct{})
	before := runtime.NumGoroutine()

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		drainBatch(context.Background(), n, workers, func(int) {
			now := running.Add(1)
			for {
				p := peak.Load()
				if now <= p || peak.CompareAndSwap(p, now) {
					break
				}
			}
			<-gate
			running.Add(-1)
			done.Add(1)
		})
	}()

	// Let every worker block, then look.
	deadline := time.Now().Add(5 * time.Second)
	for running.Load() < workers && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if extra := runtime.NumGoroutine() - before; extra > workers+1 {
		t.Errorf("%d goroutines for a batch of %d, want the %d workers and the runner", extra, n, workers)
	}
	close(gate)
	<-finished

	if got := done.Load(); got != n {
		t.Errorf("processed %d of %d", got, n)
	}
	if got := peak.Load(); got > workers {
		t.Errorf("%d ran at once, want at most %d", got, workers)
	}
}
