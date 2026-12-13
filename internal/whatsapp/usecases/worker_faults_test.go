package usecases

// Fault injection for the WhatsApp worker: shutdown and crashes in the
// middle of a send, a database that stops answering, a claim taken over
// while a send waited, a delivery that panics, and webhooks delivered twice.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gsoultan/qontak-sdk/qontaktest"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

const directRoute = "POST /broadcasts/whatsapp/direct"

// hookRT runs a hook around each call to the fake provider. The call
// itself always reaches the fake, so the fake's request log is what the
// provider saw.
type hookRT struct {
	base  http.RoundTripper
	after func(req *http.Request, resp *http.Response, err error) (*http.Response, error)
}

func (h *hookRT) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := h.base.RoundTrip(req.WithContext(context.WithoutCancel(req.Context())))
	if h.after != nil {
		return h.after(req, resp, err)
	}
	return resp, err
}

func isRoute(req *http.Request, route string) bool {
	m, path, _ := strings.Cut(route, " ")
	return req.Method == m && strings.HasSuffix(req.URL.Path, path)
}

type faultyRepo struct {
	repositories.Repository
	finishFails     atomic.Int32
	finishBulkFails atomic.Int32
}

func (r *faultyRepo) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	if r.finishFails.Add(-1) >= 0 {
		return false, errors.New("driver: bad connection")
	}
	return r.Repository.Finish(ctx, d)
}

func (r *faultyRepo) FinishBulk(ctx context.Context, m *entities.Message) (bool, error) {
	if r.finishBulkFails.Add(-1) >= 0 {
		return false, errors.New("driver: bad connection")
	}
	return r.Repository.FinishBulk(ctx, m)
}

// worker builds a worker on repo whose calls to the fake pass through rt.
func (e *env) hookedWorker(repo repositories.Repository, rt *hookRT) *Worker {
	base := e.fake.Server.Client()
	rt.base = base.Transport
	w := NewWorker(repo, NewTestGateway(&http.Client{Transport: rt, Timeout: 5 * time.Second}), e.notes, nil)
	w.now = e.clock.now
	w.events.now = e.clock.now
	return w
}

func (e *env) directSend(p *entities.Provider, numbers ...string) string {
	e.t.Helper()
	res, err := e.sends.Send(context.Background(), storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients(numbers...)})
	if err != nil {
		e.t.Fatal(err)
	}
	return res.Message.ID
}

func (e *env) deliveriesOf(id string) []*entities.Delivery {
	e.t.Helper()
	_, ds, err := e.sends.Get(context.Background(), storetest.TenantA, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return ds
}

// Shutdown arrives just as the provider accepts. Before the fix the answer
// was written with the cancelled context, the write failed, the claim
// lapsed and the next pass sent the message a second time.
func TestShutdownAfterProviderAcceptedRecordsIt(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001")
	ctx, cancel := context.WithCancel(context.Background())
	w := e.hookedWorker(e.repo, &hookRT{after: func(req *http.Request, resp *http.Response, err error) (*http.Response, error) {
		if isRoute(req, directRoute) {
			cancel()
		}
		return resp, err
	}})
	w.RunOnce(ctx)
	if d := e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeAccepted || d.BroadcastID == "" || d.HTTPStatus < 0 {
		t.Fatalf("after shutdown at accept: %+v", d)
	}
	e.clock.add(claimLease + time.Second)
	if n := e.worker.RunOnce(context.Background()); n != 0 {
		t.Fatalf("an accepted send was claimed again (%d)", n)
	}
	if n := len(e.fake.RequestsTo(directRoute)); n != 1 {
		t.Fatalf("the provider saw %d sends, want 1", n)
	}
	if n := len(e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED)); n != 1 {
		t.Fatalf("%d ACCEPTED webhooks", n)
	}
}

// The process dies after the provider took the message and before the
// answer is written. The next process must not send it again: it fails the
// delivery as unknown, which the tenant can check and retry by hand.
func TestCrashAfterSendIsNotSentTwice(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001")
	fr := &faultyRepo{Repository: e.repo}
	fr.finishFails.Store(1 << 20) // the database is gone for the rest of this process
	e.hookedWorker(fr, &hookRT{}).RunOnce(context.Background())
	if d := e.deliveriesOf(id)[0]; d.HTTPStatus != entities.HTTPInFlight {
		t.Fatalf("the send was not marked in flight: %+v", d)
	}

	// A new process, after the dead one's lease.
	e.clock.add(claimLease + time.Second)
	if n := e.worker.RunOnce(context.Background()); n != 1 {
		t.Fatalf("claimed %d", n)
	}
	d := e.deliveriesOf(id)[0]
	if d.Outcome != entities.OutcomeFailed || d.ErrorText != diedMidSend || d.HTTPStatus != 0 {
		t.Fatalf("after restart: %+v", d)
	}
	if n := len(e.fake.RequestsTo(directRoute)); n != 1 {
		t.Fatalf("the provider saw %d sends, want 1", n)
	}
	if n := len(e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_FAILED)); n != 1 {
		t.Fatalf("%d FAILED webhooks", n)
	}
	// The tenant may still send it again by hand.
	if n, err := e.sends.Retry(context.Background(), storetest.TenantA, []string{d.ID}); n != 1 || err != nil {
		t.Fatalf("Retry = %d, %v", n, err)
	}
	e.worker.RunOnce(context.Background())
	if d := e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeAccepted {
		t.Fatalf("after a manual retry: %+v", d)
	}
}

// The database drops a connection as the answer is written. The write is
// retried, the send is recorded and goes once.
func TestDatabaseBlipWhileRecordingIsRiddenOut(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001")
	fr := &faultyRepo{Repository: e.repo}
	fr.finishFails.Store(2)
	e.hookedWorker(fr, &hookRT{}).RunOnce(context.Background())
	if d := e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeAccepted || d.HTTPStatus < 0 {
		t.Fatalf("after a blip: %+v", d)
	}
	if n := len(e.fake.RequestsTo(directRoute)); n != 1 {
		t.Fatalf("the provider saw %d sends", n)
	}
}

// A worker's claim lapses while it waits (a long rate-limit wait) and
// another instance takes the delivery and sends it. The first must not.
func TestClaimTakenOverWhileWaitingIsNotSent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001")

	stale, err := e.repo.ClaimDue(ctx, e.clock.now(), claimLease, 10)
	if err != nil || len(stale) != 1 {
		t.Fatalf("claim: %v %d", err, len(stale))
	}
	e.clock.add(claimLease + time.Second)
	if n := e.worker.RunOnce(ctx); n != 1 {
		t.Fatalf("the second instance claimed %d", n)
	}
	got, _ := e.worker.provider(ctx, p.ID)
	msg, _ := e.repo.GetMessage(ctx, storetest.TenantA, id)
	e.worker.deliver(ctx, stale[0], msg, got)

	if n := len(e.fake.RequestsTo(directRoute)); n != 1 {
		t.Fatalf("the provider saw %d sends, want 1", n)
	}
	if d := e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeAccepted {
		t.Fatalf("delivery = %+v", d)
	}
}

// One delivery panics. It fails alone, the other is sent, and the worker
// keeps running.
func TestPoisonedDeliveryFailsAlone(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001", "628110002")
	w := e.hookedWorker(e.repo, &hookRT{after: func(req *http.Request, resp *http.Response, err error) (*http.Response, error) {
		if isRoute(req, directRoute) && len(e.fake.RequestsTo(directRoute)) == 2 {
			panic("poisoned")
		}
		return resp, err
	}})
	w.RunOnce(context.Background())
	var ok, failed int
	for _, d := range e.deliveriesOf(id) {
		switch d.Outcome {
		case entities.OutcomeAccepted:
			ok++
		case entities.OutcomeFailed:
			if strings.HasPrefix(d.ErrorText, "internal error") && d.HTTPStatus == 0 {
				failed++
			}
		}
	}
	if ok != 1 || failed != 1 {
		t.Fatalf("accepted %d, failed %d: %+v", ok, failed, e.deliveriesOf(id))
	}
	e.clock.add(24 * time.Hour)
	if n := w.RunOnce(context.Background()); n != 0 {
		t.Fatalf("the poisoned delivery was claimed again (%d)", n)
	}
}

// Providers retry webhooks. The same status, twice, must reach the tenant
// once.
func TestDuplicateStatusWebhookIsForwardedOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	secret := connect(t, e, p)
	id := e.directSend(p, "628110001")
	e.worker.RunOnce(ctx)
	d := e.deliveriesOf(id)[0]
	body := qontaktest.BroadcastStatus(d.BroadcastID, "log-1", "+628110001", "delivered", "", e.clock.now())
	for range 3 {
		if err := e.hook(ctx, p.ID, secret, body); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS); len(got) != 1 {
		t.Fatalf("%d STATUS webhooks for one status sent three times", len(got))
	}
	// An older status arriving late changes nothing either.
	late := qontaktest.BroadcastStatus(d.BroadcastID, "log-1", "+628110001", "sent", "", e.clock.now())
	if err := e.hook(ctx, p.ID, secret, late); err != nil {
		t.Fatal(err)
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS); len(got) != 1 {
		t.Fatalf("%d STATUS webhooks after a late, older status", len(got))
	}
	if d := e.deliveriesOf(id)[0]; d.Status != entities.StatusDelivered {
		t.Fatalf("status went backwards: %v", d.Status)
	}
}

// The process dies after Qontak took the bulk broadcast and before it was
// written. A broadcast goes to a whole contact list, so it must never be
// asked for twice.
func TestBulkBroadcastIsNeverAskedForTwice(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Mode: entities.ModeBulk, Recipients: recipients("628110001", "628110002"),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunBulk(ctx) // upload
	e.clock.add(importPoll)

	fr := &faultyRepo{Repository: e.repo}
	fr.finishBulkFails.Store(1 << 20)
	e.hookedWorker(fr, &hookRT{}).RunBulk(ctx) // broadcast taken, result never written
	if n := len(e.fake.RequestsTo("POST /broadcasts/whatsapp")); n != 1 {
		t.Fatalf("%d broadcasts", n)
	}

	e.clock.add(bulkLease + time.Second)
	e.worker.RunBulk(ctx)
	if n := len(e.fake.RequestsTo("POST /broadcasts/whatsapp")); n != 1 {
		t.Fatalf("the broadcast was asked for %d times", n)
	}
	m, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if m.BulkState != entities.BulkFailed || m.BulkError != bulkDiedMidSend {
		t.Fatalf("message = %+v", m)
	}
	for _, d := range ds {
		if d.Outcome != entities.OutcomeFailed {
			t.Fatalf("delivery = %+v", d)
		}
	}
}

// Qontak answers 429, then 503, then accepts: each wait is honoured and the
// message goes once.
func TestRateLimitThenUnavailableThenAccepted(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	id := e.directSend(p, "628110001")
	e.fake.Fail(directRoute, qontaktest.Failure{Status: 429, Body: `{"error":{"messages":["slow down"]}}`})
	e.worker.RunOnce(ctx)
	d := e.deliveriesOf(id)[0]
	if d.Outcome != entities.OutcomeRetrying || d.Attempts != 1 {
		t.Fatalf("after 429: %+v", d)
	}
	e.clock.add(retryDelay(1, 0) + time.Second)
	e.fake.Fail(directRoute, qontaktest.Failure{Status: 503, Body: `{}`})
	e.worker.RunOnce(ctx)
	if d = e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeRetrying || d.Attempts != 2 {
		t.Fatalf("after 503: %+v", d)
	}
	e.clock.add(retryDelay(2, 0) + time.Second)
	e.worker.RunOnce(ctx)
	if d = e.deliveriesOf(id)[0]; d.Outcome != entities.OutcomeAccepted || d.Attempts != 3 {
		t.Fatalf("after accept: %+v", d)
	}
	if n := len(e.fake.RequestsTo(directRoute)); n != 3 {
		t.Fatalf("%d calls", n)
	}
}
