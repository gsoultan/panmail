package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
	"github.com/gsoultan/panmail/internal/telegram/repositories/stores/postgres"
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
	t         *testing.T
	api       *fakeAPI
	repo      repositories.Repository
	clock     *clock
	notes     *notifier
	worker    *Worker
	bots      *Bots
	sends     *Sends
	inbox     *Inbox
	publicURL string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	api := newFakeAPI(t)
	key, _ := secrets.GenerateKey()
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	conn := storetest.NewConnection(t)
	e := &env{
		t: t, api: api, repo: postgres.NewStore(conn, ring),
		clock: &clock{t: time.Now().UTC().Truncate(time.Millisecond)}, notes: &notifier{},
		publicURL: "https://panmail.example",
	}
	gw := NewTestGateway(api.srv.Client(), api.srv.URL)
	e.worker = NewWorker(e.repo, gw, e.notes, nil)
	e.worker.now = e.clock.now
	e.worker.events.now = e.clock.now
	e.bots = NewBots(e.repo, gw, e.worker, true, func() string { return e.publicURL })
	e.bots.now = e.clock.now
	e.sends = NewSends(e.repo, e.worker)
	e.sends.now = e.clock.now
	e.inbox = NewInbox(e.repo, gw, e.worker, e.notes, nil)
	e.inbox.now = e.clock.now
	answers := responses.NewStore(conn)
	e.worker.SetResponses(responses.NewRecorder(answers))
	e.sends.SetResponses(answers)
	return e
}

func (e *env) bot() *entities.Bot {
	e.t.Helper()
	b, err := e.bots.Create(context.Background(), storetest.TenantA, &entities.Bot{Name: "main", Token: testToken})
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// connect connects the bot's webhook and returns the secret Telegram was
// given.
func (e *env) connect(b *entities.Bot) string {
	e.t.Helper()
	if _, err := e.bots.ConnectWebhook(context.Background(), storetest.TenantA, b.ID, false); err != nil {
		e.t.Fatal(err)
	}
	calls := e.api.of("setWebhook")
	return calls[len(calls)-1].fields["secret_token"].(string)
}

func (e *env) update(b *entities.Bot, secret string, v any) []byte {
	e.t.Helper()
	body, _ := json.Marshal(v)
	answer, err := e.inbox.HandleWebhook(context.Background(), b.ID, secret, body)
	if err != nil {
		e.t.Fatal(err)
	}
	return answer
}

func (e *env) send(in SendInput) *SendResult {
	e.t.Helper()
	res, err := e.sends.Send(context.Background(), storetest.TenantA, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) deliveries(messageID string) map[string]*entities.Delivery {
	e.t.Helper()
	ds, err := e.repo.DeliveriesOf(context.Background(), storetest.TenantA, messageID, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]*entities.Delivery{}
	for _, d := range ds {
		out[d.ChatID] = d
	}
	return out
}

func text(s string) entities.Content { return entities.Content{Type: "text", Text: s} }

func TestABotIsCheckedWithTelegram(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	if b.Username != "acme_bot" || b.TelegramID != 123456789 || !b.CanJoinGroups || b.Token != "" {
		t.Errorf("bot = %+v", b)
	}
	_, err := e.bots.Create(ctx, storetest.TenantA, &entities.Bot{Name: "other", Token: "123456789:AAEwrongwrongwrongwrongwrong_xyz"})
	var inv *InvalidError
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "refused this token") {
		t.Errorf("a refused token: %v", err)
	}
	if _, err := e.bots.Create(ctx, storetest.TenantA, &entities.Bot{Name: "x", Token: "not a token"}); !errors.As(err, &inv) {
		t.Errorf("a malformed token: %v", err)
	}
	if _, err := e.bots.Create(ctx, storetest.TenantA, &entities.Bot{Name: "main", Token: testToken}); !errors.As(err, &inv) {
		t.Errorf("a repeated name: %v", err)
	}
	if _, err := NewBots(e.repo, e.bots.gateway, nil, false, nil).Create(ctx, storetest.TenantA, &entities.Bot{Name: "y", Token: testToken}); !errors.Is(err, ErrEncryptionUnavailable) {
		t.Errorf("without a key: %v", err)
	}
	res, err := e.bots.Verify(ctx, storetest.TenantA, b.ID)
	if err != nil || !res.OK || res.Webhook == nil || res.Webhook.PointsHere {
		t.Fatalf("verify = %+v, %v", res, err)
	}
	if _, err := e.bots.Get(ctx, storetest.TenantB, b.ID); !errors.Is(err, ErrBotNotFound) {
		t.Errorf("tenant B reads the bot: %v", err)
	}
}

func TestTheWebhookTakesUpdatesUnderItsSecret(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()

	e.publicURL = ""
	if _, err := e.bots.ConnectWebhook(ctx, storetest.TenantA, b.ID, false); !errors.Is(err, ErrNoPublicURL) {
		t.Errorf("without a public URL: %v", err)
	}
	e.publicURL = "https://panmail.example"
	secret := e.connect(b)
	call := e.api.of("setWebhook")[0]
	if call.fields["url"] != "https://panmail.example/hooks/telegram/"+b.ID || len(secret) < 32 {
		t.Errorf("setWebhook = %+v", call.fields)
	}
	if res, _ := e.bots.Verify(ctx, storetest.TenantA, b.ID); !res.Webhook.PointsHere {
		t.Error("verify does not see the webhook pointing here")
	}

	msg := map[string]any{"update_id": 1, "message": map[string]any{
		"message_id": 7, "date": 1765000000, "text": "Is my order ready?",
		"from": map[string]any{"id": 42, "first_name": "Budi", "username": "budi"},
		"chat": map[string]any{"id": 42, "type": "private", "first_name": "Budi", "username": "budi"},
	}}
	body, _ := json.Marshal(msg)
	if _, err := e.inbox.HandleWebhook(ctx, b.ID, "wrong", body); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("a wrong secret: %v", err)
	}
	if _, err := e.inbox.HandleWebhook(ctx, storetest.ID("nobody"), secret, body); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("an unknown bot: %v", err)
	}
	e.update(b, secret, msg)
	e.update(b, secret, msg) // Telegram repeats an update it was not sure of.
	got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED)
	if len(got) != 1 {
		t.Fatalf("%d MESSAGE_RECEIVED events, want 1", len(got))
	}
	ev := got[0].payload.(InboundEvent)
	if ev.ChatID != "42" || ev.Text != "Is my order ready?" || ev.FromUsername != "budi" || ev.TelegramMessageID != 7 {
		t.Errorf("event = %+v", ev)
	}

	// An edit changes the stored text and is reported as one.
	e.update(b, secret, map[string]any{"update_id": 2, "edited_message": map[string]any{
		"message_id": 7, "date": 1765000000, "edit_date": 1765000100, "text": "Is order A-1042 ready?",
		"from": map[string]any{"id": 42, "first_name": "Budi"}, "chat": map[string]any{"id": 42, "type": "private"},
	}})
	got = e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED)
	if len(got) != 2 || !got[1].payload.(InboundEvent).Edited {
		t.Errorf("edit events = %+v", got)
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, b.ID, "", 10, time.Time{})
	if len(convs) != 1 || convs[0].Unread != 1 || convs[0].Title != "Budi" {
		t.Fatalf("conversations = %+v", convs)
	}
	_, hist, err := e.inbox.Messages(ctx, storetest.TenantA, convs[0].ID, 10, time.Time{}, "A-1042")
	if err != nil || len(hist) != 1 || !hist[0].Edited {
		t.Errorf("history search = %+v, %v", hist, err)
	}

	// A button press is acknowledged in the answer and recorded.
	answer := e.update(b, secret, map[string]any{"update_id": 3, "callback_query": map[string]any{
		"id": "cbq1", "data": "order:A-1042", "from": map[string]any{"id": 42, "first_name": "Budi"},
		"message": map[string]any{"message_id": 101, "date": 1765000000, "chat": map[string]any{"id": 42, "type": "private"}},
	}})
	if !strings.Contains(string(answer), `"answerCallbackQuery"`) || !strings.Contains(string(answer), "cbq1") {
		t.Errorf("answer = %s", answer)
	}
	got = e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED)
	if last := got[len(got)-1].payload.(InboundEvent); last.Type != "callback" || last.CallbackData != "order:A-1042" {
		t.Errorf("callback event = %+v", last)
	}

	// Blocking the bot marks the chat and stops replies.
	e.update(b, secret, map[string]any{"update_id": 4, "my_chat_member": map[string]any{
		"chat": map[string]any{"id": 42, "type": "private"}, "from": map[string]any{"id": 42, "first_name": "Budi"},
		"date":            1765000200,
		"old_chat_member": map[string]any{"status": "member", "user": map[string]any{"id": 123456789}},
		"new_chat_member": map[string]any{"status": "kicked", "user": map[string]any{"id": 123456789}},
	}})
	st := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS)
	if len(st) != 1 || !st[0].payload.(ChatStatusEvent).Blocked || st[0].payload.(ChatStatusEvent).NewStatus != "kicked" {
		t.Errorf("chat status events = %+v", st)
	}
	if _, err := e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, text("hi"), 0); !errors.Is(err, ErrChatBlocked) {
		t.Errorf("reply to a blocked chat: %v", err)
	}

	if _, err := e.bots.DisconnectWebhook(ctx, storetest.TenantA, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.inbox.HandleWebhook(ctx, b.ID, secret, body); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("after disconnecting: %v", err)
	}
}

func TestASendGoesToEveryChatAndIntoItsHistory(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	content := text("Your parcel left the warehouse")
	content.Buttons = [][]entities.Button{{{Text: "Track", URL: "https://example.com/t/1"}}}
	in := SendInput{
		BotID: b.ID, Content: content, IdempotencyKey: "order-1",
		Recipients: []Recipient{{ChatID: "42", Name: "Budi"}, {ChatID: "@acme_news"}},
		Metadata:   map[string]string{"order": "A-1042"},
	}
	res := e.send(in)
	if res.Message.Recipients != 2 || len(res.Deliveries) != 2 {
		t.Fatalf("send = %+v", res)
	}
	if dup := e.send(in); !dup.Duplicate || dup.Message.ID != res.Message.ID {
		t.Errorf("repeat = %+v", dup)
	}
	in.Content.Text = "something else"
	if _, err := e.sends.Send(ctx, storetest.TenantA, in); !errors.Is(err, ErrIdempotencyConflict) {
		t.Errorf("reused key: %v", err)
	}

	if n := e.worker.RunOnce(ctx); n != 2 {
		t.Fatalf("claimed %d", n)
	}
	calls := e.api.of("sendMessage")
	if len(calls) != 2 {
		t.Fatalf("%d sendMessage calls", len(calls))
	}
	if kb, _ := json.Marshal(calls[0].fields["reply_markup"]); !strings.Contains(string(kb), "https://example.com/t/1") {
		t.Errorf("buttons = %s", kb)
	}
	ds := e.deliveries(res.Message.ID)
	for chat, d := range ds {
		if d.Outcome != entities.OutcomeSent || d.TelegramMessageID == 0 || d.Attempts != 1 || !d.SendingAt.IsZero() {
			t.Errorf("%s: %+v", chat, d)
		}
	}
	sent := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_SENT)
	if len(sent) != 2 || sent[0].payload.(SendEvent).Metadata["order"] != "A-1042" {
		t.Errorf("SENT events = %+v", sent)
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, b.ID, "", 10, time.Time{})
	if len(convs) != 2 {
		t.Fatalf("%d conversations, want one per chat", len(convs))
	}
	hits, err := e.inbox.Search(ctx, storetest.TenantA, b.ID, "warehouse", 10)
	if err != nil || len(hits) != 2 || hits[0].Message.Direction != entities.DirectionOutbound || hits[0].Message.DeliveryID == "" {
		t.Errorf("search = %+v, %v", hits, err)
	}
	c, _ := e.sends.Report(ctx, storetest.TenantA, b.ID, time.Time{}, time.Time{})
	if c.Total != 2 || c.Sent != 2 {
		t.Errorf("report = %+v", c)
	}
}

func TestAnUploadedFileGoesUpOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	md, err := e.bots.UploadMedia(ctx, storetest.TenantA, b.ID, "invoice.pdf", "", []byte("%PDF-1.7 invoice"))
	if err != nil || md.ContentType != "application/pdf" {
		t.Fatalf("upload = %+v, %v", md, err)
	}
	res := e.send(SendInput{
		BotID: b.ID, Content: entities.Content{Type: "document", Text: "Your invoice", MediaID: md.ID},
		Recipients: []Recipient{{ChatID: "41"}, {ChatID: "42"}, {ChatID: "43"}},
	})
	if res.Message.FileName != "invoice.pdf" {
		t.Errorf("file name = %q", res.Message.FileName)
	}
	e.worker.RunOnce(ctx)
	calls := e.api.of("sendDocument")
	uploads := 0
	for _, c := range calls {
		if c.upload != nil {
			uploads++
			if string(c.upload) != "%PDF-1.7 invoice" || c.fileName != "invoice.pdf" {
				t.Errorf("upload = %q as %q", c.upload, c.fileName)
			}
		} else if c.fields["document"] != "FILE1" {
			t.Errorf("a later delivery sent %v, want Telegram's file id", c.fields["document"])
		}
	}
	if len(calls) != 3 || uploads != 1 {
		t.Errorf("%d calls with %d uploads, want 3 with 1", len(calls), uploads)
	}
	if m, _ := e.repo.GetMessage(ctx, storetest.TenantA, res.Message.ID); m.FileID != "FILE1" {
		t.Errorf("message file id = %q", m.FileID)
	}
	// Another bot's file is not this bot's to send.
	other, err := e.bots.Create(ctx, storetest.TenantA, &entities.Bot{Name: "second", Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sends.Send(ctx, storetest.TenantA, SendInput{BotID: other.ID, Content: entities.Content{Type: "document", MediaID: md.ID},
		Recipients: []Recipient{{ChatID: "41"}}}); !errors.Is(err, ErrMediaNotFound) {
		t.Errorf("another bot's file: %v", err)
	}
}

func TestFailuresAreSortedOut(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	e.api.fail("sendMessage", 403, "Forbidden: bot was blocked by the user", "")
	e.api.fail("sendMessage", 400, "Bad Request: chat not found", "")
	e.api.fail("sendMessage", 429, "Too Many Requests: retry after 40", `{"retry_after":40}`)
	e.api.fail("sendMessage", 500, "Internal Server Error", "")
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}, {ChatID: "2"}, {ChatID: "3"}, {ChatID: "4"}}})
	e.worker.wait(ctx, b) // the limiter's first token
	// One at a time, so each call meets the reply queued for it.
	e.worker.RunOnceSerial(ctx)
	ds := e.deliveries(res.Message.ID)
	want := map[string]struct {
		o entities.Outcome
		f entities.Failure
	}{
		"1": {entities.OutcomeFailed, entities.FailureBlocked},
		"2": {entities.OutcomeFailed, entities.FailureChatNotFound},
		"3": {entities.OutcomeRetrying, entities.FailureNone},
		"4": {entities.OutcomeFailed, entities.FailureUnknown},
	}
	for chat, w := range want {
		d := ds[chat]
		if d.Outcome != w.o || d.Failure != w.f {
			t.Errorf("chat %s: outcome %d failure %d (%s), want %d %d", chat, d.Outcome, d.Failure, d.ErrorText, w.o, w.f)
		}
	}
	if d := ds["3"]; d.NextAttemptAt.Sub(e.clock.now()) < 40*time.Second {
		t.Errorf("retry_after not honoured: next attempt in %s", d.NextAttemptAt.Sub(e.clock.now()))
	}
	failed := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_FAILED)
	if len(failed) != 3 {
		t.Errorf("%d FAILED events, want 3", len(failed))
	}
	if st := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS); len(st) != 1 {
		t.Errorf("%d CHAT_STATUS events for the blocked chat, want 1", len(st))
	}

	n, err := e.sends.Retry(ctx, storetest.TenantA, []string{ds["2"].ID})
	if err != nil || n != 1 {
		t.Fatalf("retry = %d, %v", n, err)
	}
	e.worker.RunOnceSerial(ctx)
	if d := e.deliveries(res.Message.ID)["2"]; d.Outcome != entities.OutcomeSent {
		t.Errorf("retried delivery = %+v", d)
	}
}

func TestARefusedTokenPausesTheBot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	e.api.fail("sendMessage", 401, "Unauthorized", "")
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	e.worker.RunOnceSerial(ctx)
	got, _ := e.repo.BotByID(ctx, b.ID)
	if got.Health != entities.HealthUnhealthy {
		t.Fatalf("health = %d", got.Health)
	}
	if ev := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY); len(ev) != 1 || ev[0].payload.(BotHealthEvent).Channel != "TELEGRAM" {
		t.Errorf("unhealthy events = %+v", ev)
	}
	d := e.deliveries(res.Message.ID)["1"]
	if d.Outcome != entities.OutcomeRetrying {
		t.Fatalf("delivery = %+v", d)
	}
	// While paused, a due delivery waits without being tried.
	e.clock.add(time.Hour)
	e.worker.RunOnceSerial(ctx)
	if n := len(e.api.of("sendMessage")); n != 1 {
		t.Errorf("%d calls while paused", n)
	}
	if r, err := e.bots.Verify(ctx, storetest.TenantA, b.ID); err != nil || !r.OK || r.Bot.Health != entities.HealthHealthy {
		t.Fatalf("verify = %+v, %v", r, err)
	}
	if ev := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED); len(ev) != 1 {
		t.Errorf("%d RECOVERED events", len(ev))
	}
	e.clock.add(time.Hour)
	e.worker.RunOnceSerial(ctx)
	if d := e.deliveries(res.Message.ID)["1"]; d.Outcome != entities.OutcomeSent {
		t.Errorf("after recovery: %+v", d)
	}
}

func TestAGroupThatBecameASupergroupIsFollowed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	e.api.fail("sendMessage", 400, "Bad Request: group chat was upgraded to a supergroup chat", `{"migrate_to_chat_id":-1001234567890}`)
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "-4242"}}})
	e.worker.RunOnceSerial(ctx)
	e.worker.RunOnceSerial(ctx)
	d := e.deliveries(res.Message.ID)["-1001234567890"]
	if d == nil || d.Outcome != entities.OutcomeSent {
		t.Fatalf("deliveries = %+v", e.deliveries(res.Message.ID))
	}
}

func TestACallCutOffMidwayIsNotSentAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "1"}}})
	ds, _ := e.repo.ClaimDue(ctx, e.clock.now(), claimLease, 10)
	if ok, err := e.repo.Begin(ctx, ds[0], e.clock.now()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// The instance stops here; another takes the delivery over later.
	e.clock.add(claimLease + time.Second)
	e.worker.RunOnceSerial(ctx)
	if n := len(e.api.of("sendMessage")); n != 0 {
		t.Errorf("sent again %d times", n)
	}
	d := e.deliveries(res.Message.ID)["1"]
	if d.Outcome != entities.OutcomeFailed || d.Failure != entities.FailureUnknown || !strings.Contains(d.ErrorText, "may or may not") {
		t.Errorf("delivery = %+v", d)
	}
}

func TestRepliesAndDownloads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.bot()
	secret := e.connect(b)
	e.update(b, secret, map[string]any{"update_id": 1, "message": map[string]any{
		"message_id": 9, "date": 1765000000, "caption": "the receipt",
		"document": map[string]any{"file_id": "DOC9", "file_name": "receipt.pdf", "mime_type": "application/pdf", "file_size": 5},
		"from":     map[string]any{"id": 42, "first_name": "Budi"}, "chat": map[string]any{"id": 42, "type": "private"},
	}})
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, "", "", 10, time.Time{})
	_, hist, _ := e.inbox.Messages(ctx, storetest.TenantA, convs[0].ID, 10, time.Time{}, "")
	if len(hist) != 1 || hist[0].Type != "document" || hist[0].FileID != "DOC9" {
		t.Fatalf("history = %+v", hist)
	}
	e.api.files["documents/file_1.pdf"] = []byte("%PDF-")
	f, err := e.inbox.Download(ctx, storetest.TenantA, hist[0].ID)
	if err != nil || string(f.Content) != "%PDF-" || f.Name != "receipt.pdf" || f.ContentType != "application/pdf" {
		t.Fatalf("download = %+v, %v", f, err)
	}
	if _, err := e.inbox.Download(ctx, storetest.TenantB, hist[0].ID); !errors.Is(err, ErrChatMessageNotFound) {
		t.Errorf("tenant B downloads: %v", err)
	}

	cm, err := e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, text("Thanks, got it"), 9)
	if err != nil || cm.Direction != entities.DirectionOutbound || cm.TelegramMessageID == 0 {
		t.Fatalf("reply = %+v, %v", cm, err)
	}
	call := e.api.of("sendMessage")[0]
	if rp, _ := json.Marshal(call.fields["reply_parameters"]); !strings.Contains(string(rp), `"message_id":9`) {
		t.Errorf("reply_parameters = %s", rp)
	}
	_, hist, _ = e.inbox.Messages(ctx, storetest.TenantA, convs[0].ID, 10, time.Time{}, "")
	if len(hist) != 2 || hist[0].Text != "Thanks, got it" {
		t.Errorf("history after reply = %+v", hist)
	}
	if err := e.inbox.MarkRead(ctx, storetest.TenantA, convs[0].ID); err != nil {
		t.Fatal(err)
	}
	e.api.fail("sendMessage", 403, "Forbidden: bot was blocked by the user", "")
	_, err = e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, text("still there?"), 0)
	var tg *TelegramError
	if !errors.As(err, &tg) {
		t.Errorf("a refused reply: %v", err)
	}
	if c, _ := e.repo.GetConversation(ctx, storetest.TenantA, convs[0].ID); !c.Blocked() {
		t.Error("a refused reply did not mark the chat blocked")
	}
}

func TestContentIsChecked(t *testing.T) {
	long := strings.Repeat("a", maxText+1)
	for _, tc := range []struct {
		name string
		c    entities.Content
		ok   bool
	}{
		{"plain text", entities.Content{Text: "hi"}, true},
		{"empty text", entities.Content{Type: "text"}, false},
		{"too long", entities.Content{Text: long}, false},
		{"html", entities.Content{Text: "<b>hi</b>", ParseMode: "HTML"}, true},
		{"unknown parse mode", entities.Content{Text: "hi", ParseMode: "unknown"}, false},
		{"photo by url", entities.Content{Type: "photo", MediaURL: "https://example.com/a.jpg"}, true},
		{"photo over http", entities.Content{Type: "photo", MediaURL: "http://example.com/a.jpg"}, false},
		{"photo without a file", entities.Content{Type: "photo"}, false},
		{"both files", entities.Content{Type: "photo", MediaURL: "https://e.x/a", MediaID: "m"}, false},
		{"long caption", entities.Content{Type: "photo", MediaURL: "https://e.x/a", Text: strings.Repeat("a", maxCaption+1)}, false},
		{"text with a file", entities.Content{Text: "hi", MediaID: "m"}, false},
		{"unknown type", entities.Content{Type: "sticker", MediaID: "m"}, false},
		{"button", entities.Content{Text: "hi", Buttons: [][]entities.Button{{{Text: "Yes", CallbackData: "yes"}}}}, true},
		{"button with both", entities.Content{Text: "hi", Buttons: [][]entities.Button{{{Text: "Yes", CallbackData: "y", URL: "https://e.x"}}}}, false},
		{"long callback", entities.Content{Text: "hi", Buttons: [][]entities.Button{{{Text: "Yes", CallbackData: strings.Repeat("y", 65)}}}}, false},
		{"empty row", entities.Content{Text: "hi", Buttons: [][]entities.Button{{}}}, false},
	} {
		c := tc.c
		if err := checkContent(&c); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	for id, ok := range map[string]bool{"123": true, "-1001234567890": true, "@acme_news": true, "@ab": false, "12a": false, "": false} {
		if _, err := checkChatID(id); (err == nil) != ok {
			t.Errorf("chat id %q: %v", id, err)
		}
	}
}
