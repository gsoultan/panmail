package usecases

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/fcm/fcmtest"
	"github.com/gsoultan/panmail/internal/push/repositories"
	pushstores "github.com/gsoultan/panmail/internal/push/repositories/stores/postgres"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/pkg/secrets"
)

type sent struct {
	tenant string
	event  panmailv1.WebhookTriggerEvent
	data   any
}

type fakeNotifier struct {
	mu   sync.Mutex
	sent []sent
}

func (f *fakeNotifier) Enqueue(tenantID string, event panmailv1.WebhookTriggerEvent, payload any) {
	f.mu.Lock()
	f.sent = append(f.sent, sent{tenantID, event, payload})
	f.mu.Unlock()
}

func (f *fakeNotifier) of(event panmailv1.WebhookTriggerEvent) []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sent
	for _, s := range f.sent {
		if s.event == event {
			out = append(out, s)
		}
	}
	return out
}

type harness struct {
	t         testing.TB
	repo      repositories.Repository
	fake      *fcmtest.Server
	gateway   *Gateway
	worker    *Worker
	notifier  *fakeNotifier
	providers *Providers
	pushes    *Pushes
	clock     time.Time
}

func newHarness(t testing.TB) *harness {
	t.Helper()
	key, err := secrets.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, notifier: &fakeNotifier{}, clock: time.Now().UTC()}
	conn := storetest.NewConnection(t)
	h.repo = pushstores.NewStore(conn, ring)
	h.fake = fcmtest.NewServer(t)
	h.gateway = NewGatewayWith(h.fake.Client(), h.fake.URL, h.fake.TokenURL())
	h.worker = NewWorker(h.repo, h.gateway, h.notifier, nil)
	h.worker.now = h.now
	h.providers = NewProviders(h.repo, h.worker, h.gateway, true)
	h.providers.now = h.now
	h.pushes = NewPushes(h.repo, h.worker, h.gateway)
	h.pushes.now = h.now
	answers := responses.NewStore(conn)
	h.worker.SetResponses(responses.NewRecorder(answers))
	h.pushes.SetResponses(answers)
	return h
}

func (h *harness) now() time.Time { return h.clock }

func (h *harness) provider() *entities.Provider {
	h.t.Helper()
	p, err := h.providers.Create(context.Background(), storetest.TenantA, &entities.Provider{
		Name: "android", ServiceAccountJSON: fcmtest.ServiceAccount(h.t, "demo-app"),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

const (
	tokA = "aaaaaaaa:APA91b-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-111111"
	tokB = "bbbbbbbb:APA91b-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-222222"
)

func (h *harness) send(p *entities.Provider, key string, tokens ...string) *SendResult {
	h.t.Helper()
	in := &SendInput{ProviderID: p.ID, IdempotencyKey: key, RecipientID: "user-1",
		Content: fcm.Content{Title: "Hi", Body: "There"}, Metadata: map[string]string{"campaign": "c1"}}
	for _, t := range tokens {
		in.Devices = append(in.Devices, Device{Token: t, Platform: entities.PlatformAndroid})
	}
	r, err := h.pushes.Send(context.Background(), storetest.TenantA, in)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) deliveries(messageID string) map[string]*entities.Delivery {
	h.t.Helper()
	_, ds, err := h.pushes.Message(context.Background(), storetest.TenantA, messageID)
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]*entities.Delivery{}
	for _, d := range ds {
		out[d.TargetDisplay] = d
	}
	return out
}

func TestSendDeliversAndDeadTokensAreNeverCalledAgain(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	h.fake.Respond = func(r fcmtest.Request) fcmtest.Reply {
		if r.Token() == tokB {
			return fcmtest.Error(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found.")
		}
		return fcmtest.Accepted()
	}

	r := h.send(p, "k1", tokA, tokB, tokA)
	if len(r.Deliveries) != 2 {
		t.Fatalf("%d deliveries, want 2 (duplicate token dropped)", len(r.Deliveries))
	}
	if n := h.worker.RunOnce(context.Background()); n != 2 {
		t.Fatalf("RunOnce claimed %d", n)
	}
	ds := h.deliveries(r.Message.ID)
	a := ds[entities.DisplayTarget(entities.TargetToken, tokA)]
	b := ds[entities.DisplayTarget(entities.TargetToken, tokB)]
	if a.Outcome != entities.OutcomeAccepted || a.FCMMessageID == "" || a.Attempts != 1 {
		t.Errorf("A = %+v", a)
	}
	if b.Outcome != entities.OutcomeInvalidToken || b.ErrorCode != entities.CodeUnregistered || b.ErrorText == "" {
		t.Errorf("B = %+v", b)
	}
	for _, req := range h.fake.Requests() {
		if req.Auth != "Bearer tok-1" || !strings.HasSuffix(req.Path, "/v1/projects/demo-app/messages:send") || req.ValidateOnly() {
			t.Errorf("request %+v", req)
		}
	}

	inv := h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID)
	if len(inv) != 1 {
		t.Fatalf("%d TOKEN_INVALID webhooks", len(inv))
	}
	ev := inv[0].data.(PushEvent)
	if ev.Token != tokB || ev.Blame != "token" || ev.ErrorCode != "UNREGISTERED" || ev.Metadata["campaign"] != "c1" || ev.RecipientID != "user-1" {
		t.Errorf("TOKEN_INVALID data = %+v", ev)
	}
	if len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED)) != 1 {
		t.Error("no ACCEPTED webhook")
	}

	// The next push to the dead token is answered without FCM.
	calls := len(h.fake.Requests())
	r2 := h.send(p, "k2", tokB)
	if d := r2.Deliveries[0]; d.Outcome != entities.OutcomeInvalidToken || !d.SkippedKnownInvalid || d.ErrorCode != entities.CodeKnownInvalid {
		t.Errorf("second send to dead token = %+v", d)
	}
	h.worker.RunOnce(context.Background())
	if len(h.fake.Requests()) != calls {
		t.Error("FCM was called for a known-dead token")
	}

	// Clearing it lets the next push through.
	if ok, err := h.pushes.ClearInvalidToken(context.Background(), storetest.TenantA, tokB, ""); !ok || err != nil {
		t.Fatalf("ClearInvalidToken = %v, %v", ok, err)
	}
	r3 := h.send(p, "k3", tokB)
	if r3.Deliveries[0].Outcome != entities.OutcomeQueued {
		t.Errorf("after clearing: %+v", r3.Deliveries[0])
	}

	// The counts reach the report.
	h.worker.flush(context.Background())
	rep, err := h.pushes.Report(context.Background(), storetest.TenantA, time.Time{}, time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Accepted != 1 || rep.InvalidTokens != 2 || rep.Attempts != 2 || rep.QueuedNow != 1 {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Days) != 7 || len(rep.Errors) == 0 {
		t.Errorf("report days %d errors %v", len(rep.Days), rep.Errors)
	}
}

func TestIdempotency(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	first := h.send(p, "same", tokA)
	again := h.send(p, "same", tokA)
	if !again.Duplicate || again.Message.ID != first.Message.ID {
		t.Errorf("retry of the same send = %+v", again)
	}
	_, err := h.pushes.Send(context.Background(), storetest.TenantA, &SendInput{
		ProviderID: p.ID, IdempotencyKey: "same", Content: fcm.Content{Title: "Different"},
		Devices: []Device{{Token: tokA}},
	})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Errorf("reused key with another push: %v", err)
	}
}

func TestRetriesFollowTheScheduleThenFail(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	h.fake.Respond = func(fcmtest.Request) fcmtest.Reply {
		return fcmtest.Error(503, "UNAVAILABLE", "UNAVAILABLE", "busy")
	}
	r := h.send(p, "k", tokA)
	for i := 0; i < maxAttempts; i++ {
		if n := h.worker.RunOnce(context.Background()); n != 1 {
			t.Fatalf("attempt %d claimed %d", i+1, n)
		}
		d := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]
		if i < maxAttempts-1 {
			if d.Outcome != entities.OutcomeRetrying || !d.NextAttemptAt.Equal(h.clock.Add(retryDelay(i+1, 0)).Truncate(time.Millisecond)) {
				t.Fatalf("attempt %d: %+v", i+1, d)
			}
			if h.worker.RunOnce(context.Background()) != 0 {
				t.Fatal("claimed before it was due")
			}
			h.clock = d.NextAttemptAt
		} else if d.Outcome != entities.OutcomeFailed || d.Attempts != maxAttempts {
			t.Fatalf("last attempt: %+v", d)
		}
	}
	if len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING)) != maxAttempts-1 ||
		len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED)) != 1 {
		t.Error("wrong webhooks for retries")
	}

	// A failed delivery can be queued again by hand.
	h.fake.Respond = nil
	id := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)].ID
	if n, err := h.pushes.Retry(context.Background(), storetest.TenantA, []string{id}); n != 1 || err != nil {
		t.Fatalf("Retry = %d, %v", n, err)
	}
	h.worker.RunOnce(context.Background())
	if d := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]; d.Outcome != entities.OutcomeAccepted {
		t.Errorf("after retry: %+v", d)
	}
}

func TestBadCredentialsPauseTheProviderUntilItRecovers(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	h.fake.TokenStatus.Store(400)

	// Three deliveries whose sends all fail on the key: the default is three
	// credential errors within five minutes.
	r := h.send(p, "k", tokA, tokB, tokA[:len(tokA)-1]+"9")
	h.worker.RunOnce(context.Background())
	got, _ := h.repo.ProviderByID(context.Background(), p.ID)
	if got.Health != entities.HealthUnhealthy || !strings.Contains(got.HealthNote, "Invalid JWT Signature") {
		t.Fatalf("provider = %+v", got)
	}
	if len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY)) != 1 {
		t.Error("no PROVIDER_UNHEALTHY webhook")
	}

	// Paused: the delivery is postponed without spending attempts.
	h.clock = h.clock.Add(time.Hour)
	before := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]
	h.worker.RunOnce(context.Background())
	after := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]
	if after.Attempts != before.Attempts || !after.NextAttemptAt.After(h.clock) {
		t.Errorf("paused delivery: before %+v after %+v", before, after)
	}

	// The key is fixed; the probe passes and the queue resumes.
	h.fake.TokenStatus.Store(200)
	h.gateway.Forget(p.ID)
	h.worker.probeUnhealthy(context.Background())
	if got, _ := h.repo.ProviderByID(context.Background(), p.ID); got.Health != entities.HealthHealthy {
		t.Errorf("not recovered: %+v", got)
	}
	if len(h.notifier.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED)) != 1 {
		t.Error("no PROVIDER_RECOVERED webhook")
	}
	h.clock = h.clock.Add(probeEvery)
	h.worker.RunOnce(context.Background())
	if d := h.deliveries(r.Message.ID)[entities.DisplayTarget(entities.TargetToken, tokA)]; d.Outcome != entities.OutcomeAccepted {
		t.Errorf("after recovery: %+v", d)
	}
}

func TestValidateStoresNothingButDeadTokens(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	h.fake.Respond = func(r fcmtest.Request) fcmtest.Reply {
		if !r.ValidateOnly() {
			t.Error("validate sent a real push")
		}
		if r.Token() == tokB {
			return fcmtest.Error(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "The registration token is not a valid FCM registration token")
		}
		return fcmtest.Accepted()
	}
	ds, err := h.pushes.Validate(context.Background(), storetest.TenantA, &SendInput{
		ProviderID: p.ID, Content: fcm.Content{Title: "Hi"},
		Devices: []Device{{Token: tokA}, {Token: tokB}},
	})
	if err != nil || len(ds) != 2 || ds[0].Outcome != entities.OutcomeAccepted || ds[1].Outcome != entities.OutcomeInvalidToken {
		t.Fatalf("Validate = %+v, %v", ds, err)
	}
	if list, _, _ := h.pushes.Deliveries(context.Background(), storetest.TenantA, ListQuery{}); len(list) != 0 {
		t.Errorf("validate stored %d deliveries", len(list))
	}
	if !h.worker.KnownInvalid(context.Background(), storetest.TenantA, entities.HashTarget(tokB)) {
		t.Error("the dead token validate found was not recorded")
	}
}

func TestVerifyAndRefusals(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	res, err := h.providers.Verify(context.Background(), storetest.TenantA, p.ID, nil)
	if err != nil || !res.OK {
		t.Fatalf("Verify = %+v, %v", res, err)
	}
	reqs := h.fake.Requests()
	if len(reqs) != 1 || !reqs[0].ValidateOnly() {
		t.Errorf("verify sent %+v", reqs)
	}
	h.fake.Respond = func(fcmtest.Request) fcmtest.Reply {
		return fcmtest.Error(403, "PERMISSION_DENIED", "SENDER_ID_MISMATCH", "SenderId mismatch")
	}
	res, err = h.providers.Verify(context.Background(), storetest.TenantA, "", &entities.Provider{ServiceAccountJSON: fcmtest.ServiceAccount(t, "other")})
	if err != nil || res.OK || !strings.Contains(res.Message, "SENDER_ID_MISMATCH") {
		t.Errorf("draft verify = %+v, %v", res, err)
	}

	var inv *InvalidError
	for _, in := range []*SendInput{
		{ProviderID: p.ID, Content: fcm.Content{Title: "x"}, Devices: []Device{{Token: tokA}}},                                     // no key
		{ProviderID: p.ID, IdempotencyKey: "k", Content: fcm.Content{Title: "x"}},                                                  // no target
		{ProviderID: p.ID, IdempotencyKey: "k", Content: fcm.Content{Title: "x"}, Topic: "news", Devices: []Device{{Token: tokA}}}, // two
		{ProviderID: p.ID, IdempotencyKey: "k", Content: fcm.Content{Title: "x", Sound: "http://x/y.mp3"}, Topic: "news"},
		{ProviderID: p.ID, IdempotencyKey: "k", Content: fcm.Content{Title: "x"}, Devices: []Device{{Token: `bad"token`}}},
	} {
		if _, err := h.pushes.Send(context.Background(), storetest.TenantA, in); !errors.As(err, &inv) {
			t.Errorf("Send(%+v) = %v, want InvalidError", in, err)
		}
	}
	if _, err := h.pushes.Send(context.Background(), storetest.TenantB, &SendInput{
		ProviderID: p.ID, IdempotencyKey: "k", Content: fcm.Content{Title: "x"}, Topic: "news",
	}); !errors.Is(err, ErrProviderNotFound) {
		t.Errorf("tenant B used tenant A's provider: %v", err)
	}
	if _, err := h.providers.Create(context.Background(), storetest.TenantA, &entities.Provider{Name: "x", ServiceAccountJSON: `{"type":"authorized_user"}`}); !errors.As(err, &inv) {
		t.Errorf("bad service account: %v", err)
	}
}

func TestWorkerStopsCleanly(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.worker.Start(ctx); close(done) }()
	h.worker.Trigger()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
}
