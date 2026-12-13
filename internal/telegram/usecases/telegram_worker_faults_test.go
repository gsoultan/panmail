package usecases

// Fault injection for the Telegram worker: shutdown during a call, a
// database that drops a connection or stays down, a claim taken over while
// a send waited, a delivery that panics, and updates Telegram delivers twice.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
)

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

type faultyRepo struct {
	repositories.Repository
	finishFails atomic.Int32
}

func (r *faultyRepo) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	if r.finishFails.Add(-1) >= 0 {
		return false, errors.New("driver: bad connection")
	}
	return r.Repository.Finish(ctx, d)
}

func (e *env) hookedWorker(repo repositories.Repository, rt *hookRT) *Worker {
	rt.base = e.api.srv.Client().Transport
	w := NewWorker(repo, NewTestGateway(&http.Client{Transport: rt, Timeout: 5 * time.Second}, e.api.srv.URL), e.notes, nil)
	w.now = e.clock.now
	w.events.now = e.clock.now
	return w
}

func isSend(req *http.Request) bool { return strings.HasSuffix(req.URL.Path, "/sendMessage") }

func TestShutdownAfterTelegramAcceptedRecordsIt(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	ctx, cancel := context.WithCancel(context.Background())
	w := e.hookedWorker(e.repo, &hookRT{after: func(req *http.Request, resp *http.Response, err error) (*http.Response, error) {
		if isSend(req) {
			cancel()
		}
		return resp, err
	}})
	w.RunOnce(ctx)
	if d := e.deliveries(res.Message.ID)["1"]; d.Outcome != entities.OutcomeSent || d.TelegramMessageID == 0 {
		t.Fatalf("after shutdown at accept: %+v", d)
	}
	e.clock.add(claimLease + time.Second)
	if n := e.worker.RunOnce(context.Background()); n != 0 {
		t.Fatalf("a sent message was claimed again (%d)", n)
	}
	if n := len(e.api.of("sendMessage")); n != 1 {
		t.Fatalf("Telegram saw %d sends", n)
	}
}

func TestDatabaseBlipWhileRecordingIsRiddenOut(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	fr := &faultyRepo{Repository: e.repo}
	fr.finishFails.Store(2)
	e.hookedWorker(fr, &hookRT{}).RunOnce(context.Background())
	if d := e.deliveries(res.Message.ID)["1"]; d.Outcome != entities.OutcomeSent {
		t.Fatalf("after a blip: %+v", d)
	}
}

func TestDatabaseDownAfterSendIsNotSentTwice(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	fr := &faultyRepo{Repository: e.repo}
	fr.finishFails.Store(1 << 20)
	e.hookedWorker(fr, &hookRT{}).RunOnce(context.Background())
	e.clock.add(claimLease + time.Second)
	e.worker.RunOnce(context.Background())
	if n := len(e.api.of("sendMessage")); n != 1 {
		t.Fatalf("Telegram saw %d sends, want 1", n)
	}
	if d := e.deliveries(res.Message.ID)["1"]; d.Outcome != entities.OutcomeFailed || d.Failure != entities.FailureUnknown {
		t.Fatalf("after restart: %+v", d)
	}
}

func TestClaimTakenOverWhileWaitingIsNotSent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	stale, err := e.repo.ClaimDue(ctx, e.clock.now(), claimLease, 10)
	if err != nil || len(stale) != 1 {
		t.Fatal(err, len(stale))
	}
	e.clock.add(claimLease + time.Second)
	if n := e.worker.RunOnce(ctx); n != 1 {
		t.Fatalf("second instance claimed %d", n)
	}
	m, _ := e.repo.GetMessage(ctx, storetest.TenantA, res.Message.ID)
	e.worker.deliver(ctx, stale[0], m, b)
	if n := len(e.api.of("sendMessage")); n != 1 {
		t.Fatalf("Telegram saw %d sends, want 1", n)
	}
}

func TestPoisonedDeliveryFailsAlone(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}, {ChatID: "2"}}})
	var n atomic.Int32
	w := e.hookedWorker(e.repo, &hookRT{after: func(req *http.Request, resp *http.Response, err error) (*http.Response, error) {
		if isSend(req) && n.Add(1) == 2 {
			panic("poisoned")
		}
		return resp, err
	}})
	w.RunOnce(context.Background())
	var sent, failed int
	for _, d := range e.deliveries(res.Message.ID) {
		switch d.Outcome {
		case entities.OutcomeSent:
			sent++
		case entities.OutcomeFailed:
			failed++
		}
	}
	if sent != 1 || failed != 1 {
		t.Fatalf("sent %d failed %d", sent, failed)
	}
	e.clock.add(24 * time.Hour)
	if n := w.RunOnce(context.Background()); n != 0 {
		t.Fatalf("poisoned delivery claimed again (%d)", n)
	}
}

func TestRepeatedUpdatesAreForwardedOnce(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	secret := e.connect(b)
	edit := map[string]any{"update_id": 2, "edited_message": map[string]any{
		"message_id": 7, "date": 1765000000, "edit_date": 1765000100, "text": "edited",
		"from": map[string]any{"id": 42, "first_name": "Budi"}, "chat": map[string]any{"id": 42, "type": "private"},
	}}
	e.update(b, secret, map[string]any{"update_id": 1, "message": map[string]any{
		"message_id": 7, "date": 1765000000, "text": "orig",
		"from": map[string]any{"id": 42, "first_name": "Budi"}, "chat": map[string]any{"id": 42, "type": "private"},
	}})
	e.update(b, secret, edit)
	e.update(b, secret, edit)
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED); len(got) != 2 {
		t.Errorf("%d MESSAGE_RECEIVED for a message and one edit delivered twice, want 2", len(got))
	}
	kick := map[string]any{"update_id": 4, "my_chat_member": map[string]any{
		"chat": map[string]any{"id": 42, "type": "private"}, "from": map[string]any{"id": 42, "first_name": "Budi"},
		"date":            1765000200,
		"old_chat_member": map[string]any{"status": "member", "user": map[string]any{"id": 123456789}},
		"new_chat_member": map[string]any{"status": "kicked", "user": map[string]any{"id": 123456789}},
	}}
	e.update(b, secret, kick)
	e.update(b, secret, kick)
	if st := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS); len(st) != 1 {
		t.Errorf("%d CHAT_STATUS for one block delivered twice, want 1", len(st))
	}
}
