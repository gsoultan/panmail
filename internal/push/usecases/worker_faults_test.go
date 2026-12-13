package usecases

// Fault injection for the push worker: shutdown and crashes in the middle of
// a send, a database that stops answering, a claim taken over mid-batch and
// a delivery that panics. Each test names the failure it guards against.

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/fcm/fcmtest"
	"github.com/gsoultan/panmail/internal/push/repositories"
)

// lockedClock is a test clock safe to read from the worker's goroutines.
type lockedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *lockedClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *lockedClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// hookedSender wraps the real gateway, so FCM (the fake) sees every call,
// and runs before/after hooks around it.
type hookedSender struct {
	Sender
	calls  atomic.Int32
	before func(n int32, body []byte)
	after  func(n int32, r Result) Result
}

func (s *hookedSender) Send(ctx context.Context, p *entities.Provider, body []byte) Result {
	n := s.calls.Add(1)
	if s.before != nil {
		s.before(n, body)
	}
	r := s.Sender.Send(context.WithoutCancel(ctx), p, body)
	if s.after != nil {
		r = s.after(n, r)
	}
	return r
}

// faultyRepo fails chosen calls.
type faultyRepo struct {
	repositories.Repository
	finishFails atomic.Int32 // fail this many Finish calls, then pass
	renewLost   atomic.Bool  // RenewClaim reports no row moved
	finishCalls atomic.Int32
}

func (r *faultyRepo) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	r.finishCalls.Add(1)
	if r.finishFails.Add(-1) >= 0 {
		return false, errors.New("driver: bad connection")
	}
	return r.Repository.Finish(ctx, d)
}

func (r *faultyRepo) RenewClaim(ctx context.Context, token string, now time.Time) (int, error) {
	if r.renewLost.Load() {
		return 0, nil
	}
	return r.Repository.RenewClaim(ctx, token, now)
}

// restart builds a second worker on the same database and FCM, as a new
// process would after a crash, sharing the harness clock.
func (h *harness) restart(clk *lockedClock) *Worker {
	w := NewWorker(h.repo, h.gateway, h.notifier, nil)
	w.now = clk.now
	return w
}

func (h *harness) only(messageID string) *entities.Delivery {
	h.t.Helper()
	for _, d := range h.deliveries(messageID) {
		return d
	}
	h.t.Fatal("no delivery")
	return nil
}

// Shutdown arrives while FCM is answering "accepted". The answer must be
// written; before the fix it was dropped, the claim lapsed, and the push
// went out a second time after the restart.
func TestShutdownAfterFCMAcceptedRecordsItAndNeverResends(t *testing.T) {
	h := newHarness(t)
	clk := &lockedClock{t: h.clock}
	h.worker.now = clk.now
	p := h.provider()
	r := h.send(p, "k", tokA)

	ctx, cancel := context.WithCancel(context.Background())
	h.worker.sender = &hookedSender{Sender: h.gateway, after: func(_ int32, r Result) Result { cancel(); return r }}
	h.worker.RunOnce(ctx)

	d := h.only(r.Message.ID)
	if d.Outcome != entities.OutcomeAccepted || d.Attempts != 1 || d.FCMMessageID == "" {
		t.Fatalf("after shutdown mid-send: %+v", d)
	}
	clk.add(claimLease + time.Second)
	if n := h.restart(clk).RunOnce(context.Background()); n != 0 {
		t.Fatalf("restarted worker claimed %d; an accepted push must not be sent again", n)
	}
	if got := len(h.fake.Requests()); got != 1 {
		t.Fatalf("FCM saw %d requests, want 1", got)
	}
	if n := len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED)); n != 1 {
		t.Fatalf("%d ACCEPTED webhooks", n)
	}
}

// The process is killed while the call is in flight, before FCM answers.
// Nothing is written; after the lease, the next process sends it once.
// Nothing is lost.
func TestKilledMidSendIsSentByTheNextProcess(t *testing.T) {
	h := newHarness(t)
	clk := &lockedClock{t: h.clock}
	h.worker.now = clk.now
	p := h.provider()
	r := h.send(p, "k", tokA, tokB)

	ctx, cancel := context.WithCancel(context.Background())
	h.worker.parallel = 1
	h.worker.sender = &hookedSender{Sender: h.gateway, before: func(int32, []byte) {}, after: func(_ int32, _ Result) Result {
		cancel()
		return Result{Verdict: verdictNetwork(), ErrorText: "context canceled"}
	}}
	h.worker.RunOnce(ctx)
	for _, d := range h.deliveries(r.Message.ID) {
		if d.Outcome != entities.OutcomeQueued || d.Attempts != 0 {
			t.Fatalf("a cut-off call must not be charged: %+v", d)
		}
	}

	w2 := h.restart(clk)
	if n := w2.RunOnce(context.Background()); n != 0 {
		t.Fatalf("claimed %d before the dead process's lease lapsed", n)
	}
	clk.add(claimLease + time.Second)
	if n := w2.RunOnce(context.Background()); n != 2 {
		t.Fatalf("claimed %d after the lease lapsed, want 2", n)
	}
	for _, d := range h.deliveries(r.Message.ID) {
		if d.Outcome != entities.OutcomeAccepted || d.Attempts != 1 {
			t.Fatalf("after restart: %+v", d)
		}
	}
}

// The database drops the connection as the result is written. The write
// is retried and the push is sent exactly once.
func TestDatabaseBlipWhileRecordingDoesNotResend(t *testing.T) {
	h := newHarness(t)
	clk := &lockedClock{t: h.clock}
	fr := &faultyRepo{Repository: h.repo}
	fr.finishFails.Store(2)
	w := NewWorker(fr, h.gateway, h.notifier, nil)
	w.now = clk.now
	p := h.provider()
	r := h.send(p, "k", tokA)

	w.RunOnce(context.Background())
	if d := h.only(r.Message.ID); d.Outcome != entities.OutcomeAccepted || d.Attempts != 1 {
		t.Fatalf("after a blip: %+v", d)
	}
	if fr.finishCalls.Load() != 3 {
		t.Fatalf("Finish called %d times, want 3", fr.finishCalls.Load())
	}
	clk.add(claimLease + time.Second)
	w.RunOnce(context.Background())
	if got := len(h.fake.Requests()); got != 1 {
		t.Fatalf("FCM saw %d requests, want 1", got)
	}
}

// The database is down for longer than the retries. The result cannot be
// written, so the push is sent again once the lease lapses: at least once,
// never lost. This pins the one duplicate that FCM, having no idempotency
// key, cannot rule out.
func TestDatabaseDownWhileRecordingIsAtLeastOnce(t *testing.T) {
	h := newHarness(t)
	clk := &lockedClock{t: h.clock}
	fr := &faultyRepo{Repository: h.repo}
	fr.finishFails.Store(1 << 20)
	w := NewWorker(fr, h.gateway, h.notifier, nil)
	w.now = clk.now
	p := h.provider()
	r := h.send(p, "k", tokA)

	w.RunOnce(context.Background())
	if d := h.only(r.Message.ID); d.Outcome != entities.OutcomeQueued {
		t.Fatalf("nothing could be written, yet: %+v", d)
	}
	fr.finishFails.Store(0)
	clk.add(claimLease + time.Second)
	w.RunOnce(context.Background())
	if d := h.only(r.Message.ID); d.Outcome != entities.OutcomeAccepted {
		t.Fatalf("after the database came back: %+v", d)
	}
	if got := len(h.fake.Requests()); got != 2 {
		t.Fatalf("FCM saw %d requests, want 2 (one unrecorded, one recorded)", got)
	}
}

// Another instance takes the batch over while this one is slow (a long
// rate-limit wait). This one must stop sending the rest of the batch.
func TestClaimTakenOverMidBatchStopsSending(t *testing.T) {
	h := newHarness(t)
	clk := &lockedClock{t: h.clock}
	fr := &faultyRepo{Repository: h.repo}
	w := NewWorker(fr, h.gateway, h.notifier, nil)
	w.now = clk.now
	w.parallel = 1
	p := h.provider()
	r := h.send(p, "k", tokA, tokB)

	// The ticker renews every few milliseconds; the first send takes long
	// enough for it to run after the claim was taken over.
	w.leaseEvery = 5 * time.Millisecond
	w.sender = &hookedSender{Sender: h.gateway, after: func(n int32, r Result) Result {
		if n == 1 {
			fr.renewLost.Store(true)
			time.Sleep(100 * time.Millisecond)
		}
		return r
	}}

	w.RunOnce(context.Background())
	if got := len(h.fake.Requests()); got != 1 {
		t.Fatalf("FCM saw %d requests; the second delivery belonged to another instance", got)
	}
	accepted := 0
	for _, d := range h.deliveries(r.Message.ID) {
		if d.Outcome == entities.OutcomeAccepted {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("%d accepted", accepted)
	}
}

// A delivery panics. It fails on its own; the rest of the batch is sent and
// the worker keeps running.
func TestPoisonedDeliveryFailsAloneWithoutCrashing(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	r := h.send(p, "k", tokA, tokB)
	h.worker.sender = &hookedSender{Sender: h.gateway, before: func(_ int32, body []byte) {
		if containsToken(body, tokB) {
			panic("poisoned payload")
		}
	}}
	h.worker.RunOnce(context.Background())

	a := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]
	b := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokB)]
	if a.Outcome != entities.OutcomeAccepted {
		t.Errorf("healthy delivery: %+v", a)
	}
	if b.Outcome != entities.OutcomeFailed || b.ErrorText == "" {
		t.Errorf("poisoned delivery: %+v", b)
	}
	if n := len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED)); n != 1 {
		t.Errorf("%d FAILED webhooks", n)
	}
	// It is final: no later pass picks it up and panics again.
	h.clock = h.clock.Add(24 * time.Hour)
	if n := h.worker.RunOnce(context.Background()); n != 0 {
		t.Errorf("claimed %d after the poison was settled", n)
	}
}

// FCM answers 429 with Retry-After, then 500, then accepts. Each answer
// is retryable, the wait honours Retry-After, and the push goes once it
// is accepted.
func TestRateLimitThenServerErrorThenAccepted(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	var n atomic.Int32
	h.fake.Respond = func(r fcmtest.Request) fcmtest.Reply {
		switch n.Add(1) {
		case 1:
			rep := fcmtest.Error(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED", "slow down")
			rep.RetryAfter = "600"
			return rep
		case 2:
			return fcmtest.Error(500, "INTERNAL", "INTERNAL", "oops")
		}
		return fcmtest.Accepted()
	}
	r := h.send(p, "k", tokA)
	h.worker.RunOnce(context.Background())
	d := h.only(r.Message.ID)
	if d.Outcome != entities.OutcomeRetrying || d.NextAttemptAt.Sub(h.clock) < 10*time.Minute-time.Second {
		t.Fatalf("after 429: %+v (Retry-After 600 must be honoured)", d)
	}
	h.clock = d.NextAttemptAt
	h.worker.RunOnce(context.Background())
	if d = h.only(r.Message.ID); d.Outcome != entities.OutcomeRetrying || d.Attempts != 2 {
		t.Fatalf("after 500: %+v", d)
	}
	h.clock = d.NextAttemptAt
	h.worker.RunOnce(context.Background())
	if d = h.only(r.Message.ID); d.Outcome != entities.OutcomeAccepted || d.Attempts != 3 {
		t.Fatalf("after accept: %+v", d)
	}
}

func verdictNetwork() fcm.Verdict {
	return fcm.Verdict{Outcome: entities.OutcomeRetrying, Code: entities.CodeNetwork}
}

func containsToken(body []byte, tok string) bool { return bytes.Contains(body, []byte(tok)) }
