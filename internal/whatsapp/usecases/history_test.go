package usecases

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/qontaktest"
)

func TestHistoryHoldsTemplatesAndTheConversation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	secret := connect(t, e, p)

	if _, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001", "628110002"),
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.worker.RunOnce(ctx); n != 2 {
		t.Fatalf("RunOnce claimed %d", n)
	}

	e.clock.add(time.Minute)
	e.fake.AddRoom(qontak.Room{ID: "room-1", Channel: qontak.ChannelWhatsApp, AccountUniqID: "628110001", ChannelIntegrationID: qontaktest.IntegrationID})
	if err := e.hook(ctx, p.ID, secret, qontaktest.CustomerMessage("room-1", "msg-1", "628110001", "Budi", "Thanks!", false, e.clock.now())); err != nil {
		t.Fatal(err)
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, "", "", 0, time.Time{})
	e.clock.add(time.Minute)
	if _, err := e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, Reply{Text: "You're welcome."}); err != nil {
		t.Fatal(err)
	}

	h, err := e.inbox.History(ctx, storetest.TenantA, "", "+62 811-0001", "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Number != "628110001" || h.CustomerName == "" || len(h.Conversations) != 1 || len(h.Items) != 3 {
		t.Fatalf("history = %+v", h)
	}
	reply, in, tmpl := h.Items[0], h.Items[1], h.Items[2]
	if reply.Direction != entities.DirectionOutbound || reply.Text != "You're welcome." || reply.ConversationID == "" {
		t.Errorf("reply = %+v", reply)
	}
	if in.Direction != entities.DirectionInbound || in.Text != "Thanks!" {
		t.Errorf("inbound = %+v", in)
	}
	if tmpl.Type != "template" || tmpl.TemplateName == "" || tmpl.MessageID == "" || tmpl.Outcome != entities.OutcomeAccepted ||
		tmpl.ProviderID != p.ID || !strings.Contains(tmpl.Text, "{{1}}") {
		t.Errorf("template = %+v", tmpl)
	}

	// Words narrow it.
	if found, err := e.inbox.History(ctx, storetest.TenantA, "", "628110001", "WELCOME you're"); err != nil || len(found.Items) != 1 || found.Items[0].ID != reply.ID {
		t.Errorf("history search = %+v, %v", found, err)
	}
	hits, err := e.inbox.Search(ctx, storetest.TenantA, "", "thanks", 0)
	if err != nil || len(hits) != 1 || hits[0].Conversation.CustomerNumber != "628110001" || hits[0].Message.Text != "Thanks!" {
		t.Errorf("Search = %+v, %v", hits, err)
	}
	if _, err := e.inbox.Search(ctx, storetest.TenantA, "", "x", 0); err == nil {
		t.Error("a one-letter search was taken")
	}

	// A number that never wrote back still has its template.
	only, err := e.inbox.History(ctx, storetest.TenantA, p.ID, "628110002", "")
	if err != nil || len(only.Items) != 1 || only.Items[0].Type != "template" || len(only.Conversations) != 0 {
		t.Fatalf("template only = %+v, %v", only, err)
	}
	// Another of your numbers has none of it.
	none, err := e.inbox.History(ctx, storetest.TenantA, "00000000-0000-0000-0000-000000000000", "628110001", "")
	if err != nil || len(none.Items) != 0 {
		t.Fatalf("other number = %+v, %v", none, err)
	}
	if _, err := e.inbox.History(ctx, storetest.TenantA, "", "not a number", ""); err == nil {
		t.Error("a bad number was taken")
	}
}

func TestFillBody(t *testing.T) {
	if got := fillBody("Hi {{1}}, invoice {{ 2 }} is {{3}}", map[string]string{"1": "Ana", "2": "INV-1"}); got != "Hi Ana, invoice INV-1 is {{3}}" {
		t.Errorf("fillBody = %q", got)
	}
}
