package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/qontaktest"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories/stores/postgres"
	"github.com/gsoultan/panmail/pkg/secrets"
)

type sentEvent struct {
	tenant  string
	event   panmailv1.WebhookTriggerEvent
	payload any
}

type notifier struct {
	mu     sync.Mutex
	events []sentEvent
}

func (n *notifier) Enqueue(tenantID string, ev panmailv1.WebhookTriggerEvent, payload any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, sentEvent{tenantID, ev, payload})
}

func (n *notifier) of(ev panmailv1.WebhookTriggerEvent) []sentEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []sentEvent
	for _, e := range n.events {
		if e.event == ev {
			out = append(out, e)
		}
	}
	return out
}

// clock is a settable time shared by every usecase of a test.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t         testing.TB
	fake      *qontaktest.Server
	repo      repositories.Repository
	clock     *clock
	notes     *notifier
	worker    *Worker
	providers *Providers
	templates *Templates
	sends     *Sends
	inbox     *Inbox
	publicURL string
}

func newEnv(t testing.TB) *env {
	t.Helper()
	fake := qontaktest.New()
	t.Cleanup(fake.Close)
	key, _ := secrets.GenerateKey()
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	conn := storetest.NewConnection(t)
	e := &env{
		t: t, fake: fake, repo: postgres.NewStore(conn, ring),
		clock: &clock{t: time.Now().UTC().Truncate(time.Millisecond)}, notes: &notifier{},
		publicURL: "https://panmail.example",
	}
	gw := NewTestGateway(fake.Server.Client())
	e.worker = NewWorker(e.repo, gw, e.notes, nil)
	e.worker.now = e.clock.now
	e.worker.events.now = e.clock.now
	e.providers = NewProviders(e.repo, gw, e.worker, true, func() string { return e.publicURL })
	e.providers.now = e.clock.now
	e.templates = NewTemplates(e.repo, gw)
	e.templates.now = e.clock.now
	e.sends = NewSends(e.repo, e.worker)
	e.sends.now = e.clock.now
	e.inbox = NewInbox(e.repo, gw, e.notes, nil)
	e.inbox.now = e.clock.now
	answers := responses.NewStore(conn)
	e.worker.SetResponses(responses.NewRecorder(answers))
	e.inbox.SetResponses(responses.NewRecorder(answers))
	e.sends.SetResponses(answers)
	return e
}

func (e *env) provider() *entities.Provider {
	e.t.Helper()
	p, err := e.providers.Create(context.Background(), storetest.TenantA, &entities.Provider{
		Name: "main", ClientID: qontaktest.ClientID, ClientSecret: qontaktest.ClientSecret,
		BaseURL: e.fake.URL, ChannelIntegrationID: qontaktest.IntegrationID,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.templates.Sync(context.Background(), storetest.TenantA, p.ID); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// hook posts body to providerID's webhook URL under secret, as Qontak does.
func (e *env) hook(ctx context.Context, providerID, secret string, body []byte) error {
	_, err := e.inbox.HandleWebhook(ctx, providerID, secret, WebhookCall{Method: "POST", Body: body})
	return err
}

func recipients(numbers ...string) []Recipient {
	out := make([]Recipient, len(numbers))
	for i, n := range numbers {
		out[i] = Recipient{Number: n, Name: "Customer " + n, Values: []string{"Budi", "INV-" + n}}
	}
	return out
}

func TestProviderIsCheckedWithQontak(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	nums, err := e.providers.Discover(ctx, storetest.TenantA, "", Credentials{
		ClientID: qontaktest.ClientID, ClientSecret: qontaktest.ClientSecret, BaseURL: e.fake.URL,
	})
	if err != nil || len(nums) != 1 || nums[0].PhoneNumber != "6281100000000" || nums[0].Cloud {
		t.Fatalf("Discover = %+v, %v", nums, err)
	}
	p := e.provider()
	if p.PhoneNumber != "6281100000000" || p.AccountName != "Test Account" || p.ClientSecret != "" {
		t.Errorf("provider = %+v", p)
	}

	tests := []struct {
		name   string
		mutate func(*entities.Provider)
	}{
		{"wrong secret", func(p *entities.Provider) { p.ClientSecret = "nope" }},
		{"unknown number", func(p *entities.Provider) { p.ChannelIntegrationID = "missing" }},
		{"no name", func(p *entities.Provider) { p.Name = " " }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := &entities.Provider{
				Name: "other", ClientID: qontaktest.ClientID, ClientSecret: qontaktest.ClientSecret,
				BaseURL: e.fake.URL, ChannelIntegrationID: qontaktest.IntegrationID,
			}
			tc.mutate(in)
			var inv *InvalidError
			if _, err := e.providers.Create(ctx, storetest.TenantA, in); !errors.As(err, &inv) {
				t.Errorf("Create = %v, want InvalidError", err)
			}
		})
	}
}

func TestBaseURLIsLimitedToMekari(t *testing.T) {
	g := NewGateway()
	for raw, ok := range map[string]bool{
		"": true, "https://api.mekari.com/qontak/chat/v1": true, "https://sandbox-api.mekari.com/qontak/chat/v1": true,
		"http://api.mekari.com": false, "https://evil.example/qontak": false, "https://mekari.com.evil.example": false,
		"https://api.mekari.com:8443/x": false,
	} {
		if err := g.CheckBaseURL(entities.KindQontak, raw); (err == nil) != ok {
			t.Errorf("CheckBaseURL(%q) = %v", raw, err)
		}
	}
	for _, k := range []entities.Kind{entities.KindMeta, entities.KindTwilio} {
		if err := g.CheckBaseURL(k, "https://api.mekari.com/qontak/chat/v1"); err == nil {
			t.Errorf("%s took a base URL", k.Label())
		}
	}
}

func TestDirectSendGoesOncePerRecipient(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	in := SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, IdempotencyKey: "order-1",
		Recipients: recipients("+62 811-0001", "628110002"), Metadata: map[string]string{"order": "1"},
	}
	res, err := e.sends.Send(ctx, storetest.TenantA, in)
	if err != nil || res.Duplicate || len(res.Deliveries) != 2 || res.Deliveries[0].ToNumber != "628110001" {
		t.Fatalf("Send = %+v, %v", res, err)
	}
	again, err := e.sends.Send(ctx, storetest.TenantA, in)
	if err != nil || !again.Duplicate || again.Message.ID != res.Message.ID {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	changed := in
	changed.Recipients = recipients("628110003")
	if _, err := e.sends.Send(ctx, storetest.TenantA, changed); !errors.Is(err, ErrIdempotencyConflict) {
		t.Errorf("reused key = %v", err)
	}

	if n := e.worker.RunOnce(ctx); n != 2 {
		t.Fatalf("RunOnce claimed %d", n)
	}
	reqs := e.fake.RequestsTo("POST /broadcasts/whatsapp/direct")
	if len(reqs) != 2 {
		t.Fatalf("%d direct sends", len(reqs))
	}
	var body qontak.DirectBroadcast
	_ = json.Unmarshal(reqs[0].JSON, &body)
	if body.ChannelIntegrationID != qontaktest.IntegrationID || len(body.Parameters.Body) != 2 ||
		body.Parameters.Body[1].ValueText == "" || body.Language.Code != "id" {
		t.Errorf("direct body = %s", reqs[0].JSON)
	}
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	for _, d := range ds {
		if d.Outcome != entities.OutcomeAccepted || d.BroadcastID == "" || len(d.Params) != 0 {
			t.Errorf("delivery = %+v", d)
		}
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED); len(got) != 2 {
		t.Errorf("%d ACCEPTED events", len(got))
	} else if ev := got[0].payload.(SendEvent); ev.Metadata["order"] != "1" || ev.Mode != "DIRECT" {
		t.Errorf("event = %+v", ev)
	}
	if n := e.worker.RunOnce(ctx); n != 0 {
		t.Errorf("sent again: %d", n)
	}
}

func TestSendIsValidated(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	base := func() SendInput {
		return SendInput{ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001")}
	}
	tests := []struct {
		name   string
		mutate func(*SendInput)
		want   error
	}{
		{"no recipients", func(in *SendInput) { in.Recipients = nil }, nil},
		{"local number", func(in *SendInput) { in.Recipients[0].Number = "0811000111" }, nil},
		{"letters", func(in *SendInput) { in.Recipients[0].Number = "62abc" }, nil},
		{"missing value", func(in *SendInput) { in.Recipients[0].Values = []string{"Budi"} }, nil},
		{"line break", func(in *SendInput) { in.Recipients[0].Values[0] = "a\nb" }, nil},
		{"duplicate", func(in *SendInput) { in.Recipients = append(in.Recipients, in.Recipients[0]) }, nil},
		{"direct with send_at", func(in *SendInput) { in.SendAt = e.clock.now().Add(time.Hour) }, nil},
		{"bad header", func(in *SendInput) { in.HeaderFormat = "GIF" }, nil},
		{"unknown template", func(in *SendInput) { in.TemplateID = "nope" }, ErrTemplateNotFound},
		{"unknown provider", func(in *SendInput) { in.ProviderID = storetest.ID("x") }, ErrProviderNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			tc.mutate(&in)
			_, err := e.sends.Send(ctx, storetest.TenantA, in)
			var inv *InvalidError
			switch {
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Errorf("err = %v, want %v", err, tc.want)
			case tc.want == nil && !errors.As(err, &inv):
				t.Errorf("err = %v, want InvalidError", err)
			}
		})
	}
	if _, err := e.sends.Send(ctx, storetest.TenantB, base()); !errors.Is(err, ErrProviderNotFound) {
		t.Errorf("tenant B used tenant A's provider: %v", err)
	}
}

func TestDirectSendRetriesOnlyWhatProvablyDidNotGo(t *testing.T) {
	tests := []struct {
		name      string
		failure   qontaktest.Failure
		outcome   entities.Outcome
		unhealthy bool
	}{
		{"rate limited", qontaktest.Failure{Status: 429, Body: `{"error":{"messages":["slow down"]}}`}, entities.OutcomeRetrying, false},
		{"refused", qontaktest.Failure{Status: 422, Body: `{"error":{"messages":["template paused"]}}`}, entities.OutcomeFailed, false},
		{"server error", qontaktest.Failure{Status: 500, Body: `{}`}, entities.OutcomeFailed, false},
		{"credentials", qontaktest.Failure{Status: 401, Body: `{}`}, entities.OutcomeRetrying, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			p := e.provider()
			res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001")})
			if err != nil {
				t.Fatal(err)
			}
			e.fake.Fail("POST /broadcasts/whatsapp/direct", tc.failure)
			e.worker.RunOnce(ctx)
			_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
			if ds[0].Outcome != tc.outcome || ds[0].ErrorText == "" {
				t.Fatalf("delivery = %+v", ds[0])
			}
			got, _ := e.providers.Get(ctx, storetest.TenantA, p.ID)
			if (got.Health == entities.HealthUnhealthy) != tc.unhealthy {
				t.Errorf("health = %v", got.Health)
			}
			if tc.outcome != entities.OutcomeRetrying {
				return
			}
			if tc.unhealthy {
				if _, err := e.providers.Verify(ctx, storetest.TenantA, p.ID); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.add(retrySchedule[1] + time.Second)
			e.worker.RunOnce(ctx)
			_, ds, _ = e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
			if ds[0].Outcome != entities.OutcomeAccepted {
				t.Errorf("after retry: %+v", ds[0])
			}
		})
	}
}

func TestBulkSendUploadsAListAndBroadcasts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Mode: entities.ModeBulk, Name: "December invoices",
		Recipients: recipients("628110001", "628110002", "628110003"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.worker.RunOnce(ctx); n != 0 {
		t.Fatalf("the direct queue took %d bulk deliveries", n)
	}
	e.worker.RunBulk(ctx)
	uploads := e.fake.RequestsTo("POST /contacts/contact_lists/async")
	if len(uploads) != 1 {
		t.Fatalf("%d uploads", len(uploads))
	}
	csv := string(uploads[0].Files["file"])
	if !strings.HasPrefix(csv, "phone_number,full_name,var_1,var_2") || !strings.Contains(csv, "628110002,Customer 628110002,Budi,INV-628110002") {
		t.Errorf("csv = %q", csv)
	}
	m, _, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if m.BulkState != entities.BulkImporting || m.ContactListID == "" {
		t.Fatalf("after upload: %+v", m)
	}

	e.clock.add(importPoll)
	e.worker.RunBulk(ctx)
	bulk := e.fake.RequestsTo("POST /broadcasts/whatsapp")
	if len(bulk) != 1 {
		t.Fatalf("%d broadcasts", len(bulk))
	}
	var bb qontak.BulkBroadcast
	_ = json.Unmarshal(bulk[0].JSON, &bb)
	if bb.Name != "December invoices" || len(bb.Parameters.Body) != 2 || bb.Parameters.Body[1].Value != "var_2" {
		t.Errorf("broadcast = %s", bulk[0].JSON)
	}
	m, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if m.BulkState != entities.BulkSent || m.BroadcastID == "" {
		t.Fatalf("after broadcast: %+v", m)
	}
	for _, d := range ds {
		if d.Outcome != entities.OutcomeAccepted || d.BroadcastID != m.BroadcastID {
			t.Errorf("delivery = %+v", d)
		}
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED); len(got) != 1 || got[0].payload.(SendEvent).Recipients != 3 {
		t.Errorf("events = %+v", got)
	}
}

func TestBulkSendWaitsOutQontaksUploadCooldown(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	res, _ := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Mode: entities.ModeBulk, Recipients: recipients("628110001"),
	})
	e.fake.Fail("POST /contacts/contact_lists/async", qontaktest.Failure{Status: 429, Body: `{"error":{"messages":["wait 5 minutes"]}}`})
	e.worker.RunBulk(ctx)
	m, _, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if m.BulkState != entities.BulkUpload || !strings.Contains(m.BulkError, "wait 5 minutes") {
		t.Fatalf("after 429: %+v", m)
	}
	e.worker.RunBulk(ctx)
	if n := len(e.fake.RequestsTo("POST /contacts/contact_lists/async")); n != 1 {
		t.Errorf("uploaded again before the cooldown: %d", n)
	}
	e.clock.add(uploadBackoff)
	e.worker.RunBulk(ctx)
	m, _, _ = e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if m.BulkState != entities.BulkImporting {
		t.Errorf("after the cooldown: %+v", m)
	}
}

func connect(t *testing.T, e *env, p *entities.Provider) string {
	t.Helper()
	if _, err := e.providers.ConnectWebhooks(context.Background(), storetest.TenantA, p.ID); err != nil {
		t.Fatal(err)
	}
	reqs := e.fake.RequestsTo("PUT /message_interactions")
	var body qontak.MessageInteractions
	_ = json.Unmarshal(reqs[len(reqs)-1].JSON, &body)
	prefix := e.publicURL + WebhookPath + p.ID + "/"
	if !strings.HasPrefix(body.URL, prefix) || !body.ReceiveMessageFromCustomer || !body.BroadcastLogStatus {
		t.Fatalf("webhook settings = %s", reqs[len(reqs)-1].JSON)
	}
	if n := len(e.fake.RequestsTo("PUT /waba_interactions")); n == 0 {
		t.Fatal("template webhook not set")
	}
	return strings.TrimPrefix(body.URL, prefix)
}

func TestWebhooksNeedAPublicURLAndTheSecret(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	e.publicURL = ""
	if _, err := e.providers.ConnectWebhooks(ctx, storetest.TenantA, p.ID); !errors.Is(err, ErrNoPublicURL) {
		t.Errorf("without a public URL: %v", err)
	}
	e.publicURL = "https://panmail.example"
	secret := connect(t, e, p)
	if err := e.hook(ctx, p.ID, "wrong", qontaktest.Verify()); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("wrong secret: %v", err)
	}
	if err := e.hook(ctx, storetest.ID("other"), secret, qontaktest.Verify()); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("wrong provider: %v", err)
	}
	if err := e.hook(ctx, p.ID, secret, qontaktest.Verify()); err != nil {
		t.Errorf("verify call: %v", err)
	}
	got, _ := e.providers.Get(ctx, storetest.TenantA, p.ID)
	if got.WebhookConnectedAt.IsZero() || got.WebhookSecretHash != HashSecret(secret) {
		t.Errorf("provider after connect = %+v", got)
	}
}

func TestInboxReceivesAndRepliesWithinTheWindow(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	secret := connect(t, e, p)
	e.fake.AddRoom(qontak.Room{ID: "room-1", Channel: qontak.ChannelWhatsApp, AccountUniqID: "628110001", ChannelIntegrationID: qontaktest.IntegrationID})

	at := e.clock.now()
	body := qontaktest.CustomerMessage("room-1", "msg-1", "628110001", "Budi", "Is my order ready?", false, at)
	for range 2 { // Qontak may call twice.
		if err := e.hook(ctx, p.ID, secret, body); err != nil {
			t.Fatal(err)
		}
	}
	recv := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_MESSAGE_RECEIVED)
	if len(recv) != 1 {
		t.Fatalf("%d MESSAGE_RECEIVED events", len(recv))
	}
	ev := recv[0].payload.(InboundEvent)
	if ev.From != "628110001" || ev.Text != "Is my order ready?" || ev.ReplyBefore != at.Add(entities.SessionWindow).Unix() {
		t.Errorf("event = %+v", ev)
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, "", "", 0, time.Time{})
	if len(convs) != 1 || convs[0].Unread != 1 {
		t.Fatalf("conversations = %+v", convs)
	}
	c := convs[0]

	e.clock.add(time.Second)
	reply, err := e.inbox.Reply(ctx, storetest.TenantA, c.ID, Reply{Text: "Yes, it ships today."})
	if err != nil {
		t.Fatal(err)
	}
	sess := e.fake.RequestsTo("POST /messages/whatsapp")
	if len(sess) != 1 || sess[0].Form["room_id"] != "room-1" || sess[0].Form["text"] != "Yes, it ships today." {
		t.Fatalf("session sends = %+v", sess)
	}
	if err := e.hook(ctx, p.ID, secret, qontaktest.MessageStatus("room-1", reply.QontakID, "read", at)); err != nil {
		t.Fatal(err)
	}
	_, msgs, _ := e.inbox.Messages(ctx, storetest.TenantA, c.ID, 0, time.Time{})
	if len(msgs) != 2 || msgs[0].Direction != entities.DirectionOutbound || msgs[0].Status != entities.StatusRead {
		t.Fatalf("messages = %+v", msgs)
	}
	if err := e.inbox.MarkRead(ctx, storetest.TenantA, c.ID); err != nil {
		t.Fatal(err)
	}

	e.clock.add(entities.SessionWindow + time.Minute)
	if _, err := e.inbox.Reply(ctx, storetest.TenantA, c.ID, Reply{Text: "Hello?"}); !errors.Is(err, ErrWindowClosed) {
		t.Errorf("after 24 hours: %v", err)
	}
	if _, err := e.inbox.Reply(ctx, storetest.TenantB, c.ID, Reply{Text: "x"}); !errors.Is(err, ErrConversationNotFound) {
		t.Errorf("tenant B replied: %v", err)
	}
}

func TestStatusAndTemplateWebhooks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	secret := connect(t, e, p)
	res, _ := e.sends.Send(ctx, storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001")})
	e.worker.RunOnce(ctx)
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)

	if err := e.hook(ctx, p.ID, secret, qontaktest.BroadcastStatus(ds[0].BroadcastID, "log-1", "+628110001", "failed", "Message undeliverable", e.clock.now())); err != nil {
		t.Fatal(err)
	}
	_, ds, _ = e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if ds[0].Status != entities.StatusFailed || ds[0].ErrorText == "" || ds[0].WaMessageID != "wamid.log-1" {
		t.Errorf("delivery = %+v", ds[0])
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS); len(got) != 1 || got[0].payload.(SendEvent).Status != "FAILED" {
		t.Errorf("status events = %+v", got)
	}

	if err := e.hook(ctx, p.ID, secret, qontaktest.TemplateStatus("tpl-2", "promo", "APPROVED")); err != nil {
		t.Fatal(err)
	}
	if tpl, _ := e.repo.GetTemplate(ctx, storetest.TenantA, p.ID, "tpl-2"); tpl == nil || !tpl.Approved() || tpl.Variables != 1 {
		t.Errorf("template = %+v", tpl)
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_TEMPLATE_STATUS); len(got) != 1 {
		t.Errorf("%d template events", len(got))
	}
}

func TestTemplatesAreValidatedBeforeSubmission(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	ok := NewTemplate{Name: "order_shipped", Category: "utility", Language: "id", Body: "Hi {{1}}, order {{2}} shipped.", BodyExamples: []string{"Budi", "A1"}}
	if err := e.templates.Create(ctx, storetest.TenantA, p.ID, ok); err != nil {
		t.Fatal(err)
	}
	bad := []func(*NewTemplate){
		func(n *NewTemplate) { n.Name = "Order Shipped" },
		func(n *NewTemplate) { n.Category = "SPAM" },
		func(n *NewTemplate) { n.BodyExamples = n.BodyExamples[:1] },
		func(n *NewTemplate) { n.Body = "Hi {{2}}"; n.BodyExamples = []string{"x"} },
	}
	for i, mutate := range bad {
		n := ok
		n.BodyExamples = append([]string(nil), ok.BodyExamples...)
		mutate(&n)
		var inv *InvalidError
		if err := e.templates.Create(ctx, storetest.TenantA, p.ID, n); !errors.As(err, &inv) {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if n := len(e.fake.RequestsTo("POST /templates/whatsapp")); n != 1 {
		t.Errorf("%d submissions reached Qontak", n)
	}
}
