package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
	"github.com/gsoultan/panmail/pkg/secrets"
)

func testKeyring(t *testing.T) *secrets.Keyring {
	t.Helper()
	key, err := secrets.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

var now = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func provider(tenant, name string) *entities.Provider {
	return &entities.Provider{
		ID: storetest.ID(tenant + name), TenantID: tenant, Name: name,
		ClientID: "client", ClientSecret: "s3cret",
		ChannelIntegrationID: "integration-1", PhoneNumber: "628111", AccountName: "Acme",
		CreatedAt: now, UpdatedAt: now,
	}
}

func newStore(t *testing.T) (repositories.Repository, *entities.Provider) {
	t.Helper()
	conn := storetest.NewConnection(t)
	s := NewStore(conn, testKeyring(t))
	p := provider(storetest.TenantA, "main")
	if err := s.CreateProvider(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return s, p
}

func TestProvidersAreSealedAndStayInTheirTenant(t *testing.T) {
	ctx := context.Background()
	conn := storetest.NewConnection(t)
	s := NewStore(conn, testKeyring(t))

	p := provider(storetest.TenantA, "main")
	if err := s.CreateProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProvider(ctx, provider(storetest.TenantA, "main")); !errors.Is(err, repositories.ErrProviderNameTaken) {
		t.Errorf("duplicate name: %v", err)
	}
	var stored string
	if err := conn.GetDB().QueryRow("SELECT credentials FROM whatsapp_providers WHERE name = $1", "main").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == p.ClientSecret || stored == "" {
		t.Errorf("secret stored as %q, want ciphertext", stored)
	}

	got, err := s.GetProvider(ctx, storetest.TenantA, p.ID, false)
	if err != nil || got == nil || got.ClientSecret != "" || got.PhoneNumber != "628111" {
		t.Fatalf("GetProvider without secret = %+v, %v", got, err)
	}
	if got, err = s.ProviderByID(ctx, p.ID); err != nil || got.ClientSecret != "s3cret" {
		t.Fatalf("ProviderByID = %+v, %v", got, err)
	}
	if other, err := s.GetProvider(ctx, storetest.TenantB, p.ID, true); err != nil || other != nil {
		t.Errorf("tenant B sees %+v, %v", other, err)
	}

	upd := *p
	upd.ClientSecret = ""
	upd.Name = "primary"
	if err := s.UpdateProvider(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ProviderByID(ctx, p.ID)
	if got.Name != "primary" || got.ClientSecret != "s3cret" {
		t.Errorf("after update: %+v", got)
	}

	if err := s.SetWebhook(ctx, storetest.TenantA, p.ID, "hash", "https://panmail.example", now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ProviderByID(ctx, p.ID)
	if got.WebhookSecretHash != "hash" || !got.WebhookConnectedAt.Equal(now) {
		t.Errorf("webhook not recorded: %+v", got)
	}

	if ok, err := s.DeleteProvider(ctx, storetest.TenantB, p.ID); err != nil || ok {
		t.Errorf("tenant B deleted: %v, %v", ok, err)
	}
	if ok, err := s.DeleteProvider(ctx, storetest.TenantA, p.ID); err != nil || !ok {
		t.Errorf("delete: %v, %v", ok, err)
	}
}

func TestStoringASecretNeedsAKey(t *testing.T) {
	s := NewStore(storetest.NewConnection(t), nil)
	if err := s.CreateProvider(context.Background(), provider(storetest.TenantA, "x")); !errors.Is(err, ErrNoEncryptionKey) {
		t.Errorf("got %v, want ErrNoEncryptionKey", err)
	}
}

func TestTemplatesAreReplacedAndUpserted(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	tpl := func(id, status string) *entities.Template {
		return &entities.Template{ProviderID: p.ID, TenantID: p.TenantID, ID: id, Name: "order_" + id,
			Language: "id", Status: status, Body: "Hi {{1}}", Variables: 1, UpdatedAt: now}
	}
	if err := s.ReplaceTemplates(ctx, p.TenantID, p.ID, []*entities.Template{tpl("a", "APPROVED"), tpl("b", "PENDING")}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceTemplates(ctx, p.TenantID, p.ID, []*entities.Template{tpl("b", "PENDING"), tpl("c", "APPROVED")}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTemplate(ctx, tpl("b", "APPROVED")); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListTemplates(ctx, p.TenantID, p.ID)
	if err != nil || len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" || !got[0].Approved() {
		t.Fatalf("templates = %+v, %v", got, err)
	}
	if other, _ := s.ListTemplates(ctx, storetest.TenantB, p.ID); len(other) != 0 {
		t.Errorf("tenant B sees %d templates", len(other))
	}
	if one, _ := s.GetTemplate(ctx, p.TenantID, p.ID, "a"); one != nil {
		t.Errorf("replaced template still there: %+v", one)
	}
}

func directSend(p *entities.Provider, key string, numbers ...string) (*entities.Message, []*entities.Delivery) {
	m := &entities.Message{
		ID: storetest.ID("m" + key), TenantID: p.TenantID, ProviderID: p.ID, IdempotencyKey: key,
		Mode: entities.ModeDirect, TemplateID: "a", TemplateName: "order", Language: "id",
		Recipients: len(numbers), Metadata: map[string]string{"order": "42"}, CreatedAt: now, UpdatedAt: now,
	}
	ds := make([]*entities.Delivery, len(numbers))
	for i, n := range numbers {
		ds[i] = &entities.Delivery{
			ID: storetest.ID(key + n), TenantID: p.TenantID, MessageID: m.ID, ProviderID: p.ID,
			ToNumber: n, ToName: "Customer " + n, Params: map[string]string{"1": "Budi"},
			Outcome: entities.OutcomeQueued, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		}
	}
	return m, ds
}

func TestDirectQueueClaimsOnceAndFinishes(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	m, ds := directSend(p, "k1", "628001", "628002")
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateMessage(ctx, m, nil); !errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
		t.Errorf("duplicate key: %v", err)
	}
	if got, _ := s.MessageByKey(ctx, p.TenantID, "k1"); got == nil || got.Metadata["order"] != "42" {
		t.Errorf("MessageByKey = %+v", got)
	}

	claimed, err := s.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil || len(claimed) != 2 || claimed[0].Params["1"] != "Budi" {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	if again, _ := s.ClaimDue(ctx, now, time.Minute, 10); len(again) != 0 {
		t.Errorf("claimed twice: %d", len(again))
	}
	// A claim older than the lease is taken again.
	stale, _ := s.ClaimDue(ctx, now.Add(2*time.Minute), time.Minute, 10)
	if len(stale) != 2 {
		t.Fatalf("stale claim = %d", len(stale))
	}

	d := claimed[0]
	d.Outcome, d.BroadcastID, d.Attempts, d.UpdatedAt = entities.OutcomeAccepted, "b-1", 1, now
	if ok, err := s.Finish(ctx, d); err != nil || ok {
		t.Errorf("finish with a lost claim = %v, %v", ok, err)
	}
	d.ClaimToken = stale[0].ClaimToken
	d.ID = stale[0].ID
	if ok, err := s.Finish(ctx, d); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}

	got, _, err := s.ApplyStatus(ctx, repositories.StatusUpdate{TenantID: p.TenantID, BroadcastID: "b-1", ToNumber: d.ToNumber, Status: entities.StatusRead, At: now})
	if err != nil || got == nil || got.Status != entities.StatusRead || len(got.Params) != 0 {
		t.Fatalf("ApplyStatus = %+v, %v", got, err)
	}
	// A late "sent" does not move a read message back.
	got, _, _ = s.ApplyStatus(ctx, repositories.StatusUpdate{TenantID: p.TenantID, BroadcastID: "b-1", ToNumber: d.ToNumber, Status: entities.StatusSent, At: now})
	if got.Status != entities.StatusRead {
		t.Errorf("status went back to %v", got.Status)
	}
	if none, _, err := s.ApplyStatus(ctx, repositories.StatusUpdate{TenantID: p.TenantID, BroadcastID: "nope", ToNumber: "1", Status: entities.StatusRead}); none != nil || err != nil {
		t.Errorf("unknown broadcast = %+v, %v", none, err)
	}

	other := stale[1]
	other.Outcome, other.ErrorText, other.UpdatedAt = entities.OutcomeFailed, "template paused", now
	if ok, _ := s.Finish(ctx, other); !ok {
		t.Fatal("finish failed delivery")
	}
	if n, err := s.Requeue(ctx, storetest.TenantB, []string{other.ID}, now); err != nil || n != 0 {
		t.Errorf("tenant B requeued %d, %v", n, err)
	}
	if n, err := s.Requeue(ctx, p.TenantID, []string{other.ID, d.ID}, now); err != nil || n != 1 {
		t.Errorf("requeue = %d, %v", n, err)
	}

	c, err := s.CountDeliveries(ctx, p.TenantID, "", time.Time{}, time.Time{})
	if err != nil || c.Total != 2 || c.Queued != 1 || c.Accepted != 1 || c.Read != 1 {
		t.Errorf("counts = %+v, %v", c, err)
	}
	list, err := s.ListDeliveries(ctx, p.TenantID, entities.Filter{Outcomes: []entities.Outcome{entities.OutcomeAccepted}})
	if err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Errorf("list = %+v, %v", list, err)
	}
	if list, _ := s.ListDeliveries(ctx, storetest.TenantB, entities.Filter{}); len(list) != 0 {
		t.Errorf("tenant B lists %d deliveries", len(list))
	}
}

func TestBulkSendClaimsAndSettles(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	m, ds := directSend(p, "bulk", "628001", "628002", "628003")
	m.Mode, m.BulkState, m.NextCheckAt = entities.ModeBulk, entities.BulkUpload, now
	for _, d := range ds {
		d.NextAttemptAt = time.Time{}
	}
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.ClaimDue(ctx, now, time.Minute, 10); len(due) != 0 {
		t.Fatalf("the direct queue took %d bulk deliveries", len(due))
	}
	claimed, err := s.ClaimBulk(ctx, now, time.Minute, 5)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("ClaimBulk = %+v, %v", claimed, err)
	}
	rs, err := s.BulkRecipients(ctx, m.ID, 0)
	if err != nil || len(rs) != 3 || rs[0].Params["1"] != "Budi" {
		t.Fatalf("recipients = %+v, %v", rs, err)
	}

	b := claimed[0]
	b.BulkState, b.ContactListID, b.NextCheckAt, b.UpdatedAt = entities.BulkImporting, "cl-1", now.Add(time.Minute), now
	if ok, err := s.FinishBulk(ctx, b); err != nil || !ok {
		t.Fatalf("FinishBulk = %v, %v", ok, err)
	}
	if early, _ := s.ClaimBulk(ctx, now, time.Minute, 5); len(early) != 0 {
		t.Errorf("claimed before the next check")
	}
	if err := s.SettleBulk(ctx, m.ID, entities.OutcomeAccepted, "bc-9", "", now); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.ApplyStatus(ctx, repositories.StatusUpdate{TenantID: p.TenantID, BroadcastID: "bc-9", ToNumber: "628002", Status: entities.StatusDelivered, At: now})
	if got == nil || got.Outcome != entities.OutcomeAccepted || got.Status != entities.StatusDelivered {
		t.Errorf("bulk status = %+v", got)
	}
}

func TestInboxRecordsOnceAndTracksTheWindow(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	in := func(qid string, dir entities.Direction, at time.Time) repositories.InboundMessage {
		return repositories.InboundMessage{
			TenantID: p.TenantID, ProviderID: p.ID, ConversationID: storetest.ID("conv"),
			RoomID: "room-1", CustomerNumber: "628001", CustomerName: "Budi",
			Message: &entities.ChatMessage{
				ID: storetest.ID(qid), TenantID: p.TenantID, QontakID: qid, Direction: dir,
				Type: "text", Text: "hello " + qid, CreatedAt: at,
			},
		}
	}
	conv, added, err := s.RecordMessage(ctx, in("q1", entities.DirectionInbound, now))
	if err != nil || !added || conv.Unread != 1 || !conv.WindowOpen(now.Add(time.Hour)) {
		t.Fatalf("first = %+v, %v, %v", conv, added, err)
	}
	if _, added, _ := s.RecordMessage(ctx, in("q1", entities.DirectionInbound, now)); added {
		t.Error("the same Qontak message was added twice")
	}
	out := in("q2", entities.DirectionOutbound, now.Add(time.Minute))
	out.Message.Status = entities.StatusPending
	conv, _, err = s.RecordMessage(ctx, out)
	if err != nil || conv.Unread != 1 || conv.LastPreview != "hello q2" || !conv.LastInboundAt.Equal(now) {
		t.Fatalf("after reply = %+v, %v", conv, err)
	}
	if cm, err := s.ApplyChatStatus(ctx, p.TenantID, "q2", entities.StatusDelivered, "", now); err != nil || cm.Status != entities.StatusDelivered {
		t.Errorf("ApplyChatStatus = %+v, %v", cm, err)
	}

	msgs, err := s.ListChatMessages(ctx, p.TenantID, conv.ID, 10, time.Time{})
	if err != nil || len(msgs) != 2 || msgs[0].QontakID != "q2" {
		t.Fatalf("messages = %+v, %v", msgs, err)
	}
	if list, _ := s.ListConversations(ctx, p.TenantID, "", "Bud", 10, time.Time{}); len(list) != 1 {
		t.Errorf("search by name found %d", len(list))
	}
	if list, _ := s.ListConversations(ctx, storetest.TenantB, "", "", 10, time.Time{}); len(list) != 0 {
		t.Errorf("tenant B sees %d conversations", len(list))
	}
	if err := s.MarkConversationRead(ctx, p.TenantID, conv.ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetConversation(ctx, p.TenantID, conv.ID); c.Unread != 0 {
		t.Errorf("unread = %d after mark read", c.Unread)
	}
}

func TestPruneKeepsWhatIsStillQueued(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	m, ds := directSend(p, "old", "628001", "628002")
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	claimed, _ := s.ClaimDue(ctx, now, time.Minute, 1)
	claimed[0].Outcome, claimed[0].UpdatedAt = entities.OutcomeAccepted, now
	if ok, _ := s.Finish(ctx, claimed[0]); !ok {
		t.Fatal("finish")
	}
	n, err := s.Prune(ctx, now.Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}
	if got, _ := s.GetMessage(ctx, p.TenantID, m.ID); got == nil {
		t.Error("the send went while a delivery is still queued")
	}
}

func TestRotateSecretsReseals(t *testing.T) {
	ctx := context.Background()
	oldKey, _ := secrets.GenerateKey()
	oldRing, _ := secrets.NewKeyring(oldKey)
	conn := storetest.NewConnection(t)
	if err := NewStore(conn, oldRing).CreateProvider(ctx, provider(storetest.TenantA, "r")); err != nil {
		t.Fatal(err)
	}
	newKey, _ := secrets.GenerateKey()
	ring, err := secrets.NewKeyring(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(conn, ring).(*store)
	for want := range []int{1, 0} {
		n, err := s.RotateSecrets(ctx)
		if err != nil || n != 1-want {
			t.Fatalf("pass %d: rotated %d, %v", want, n, err)
		}
	}
	got, err := NewStore(conn, ring).ProviderByID(ctx, storetest.ID(storetest.TenantA+"r"))
	if err != nil || got.ClientSecret != "s3cret" {
		t.Fatal(fmt.Sprint(got, err))
	}
}

func TestSearchChatMessages(t *testing.T) {
	ctx := context.Background()
	s, p := newStore(t)
	other := provider(storetest.TenantA, "second")
	other.ChannelIntegrationID = "integration-2"
	if err := s.CreateProvider(ctx, other); err != nil {
		t.Fatal(err)
	}
	add := func(prov *entities.Provider, conv, room, number, name, qid, text string, at time.Time) {
		t.Helper()
		if _, _, err := s.RecordMessage(ctx, repositories.InboundMessage{
			TenantID: prov.TenantID, ProviderID: prov.ID, ConversationID: storetest.ID(conv),
			RoomID: room, CustomerNumber: number, CustomerName: name,
			Message: &entities.ChatMessage{
				ID: storetest.ID(qid), TenantID: prov.TenantID, QontakID: qid, Direction: entities.DirectionInbound,
				Type: "text", Text: text, CreatedAt: at,
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	add(p, "c1", "room-1", "628001", "Budi Santoso", "q1", "Where is my invoice?", now)
	add(p, "c1", "room-1", "628001", "Budi Santoso", "q2", "The parcel arrived, thanks", now.Add(time.Minute))
	add(other, "c2", "room-2", "628002", "Ana", "q3", "Invoice 50% paid_today", now.Add(2*time.Minute))

	ids := func(list []*entities.ChatMessage) []string {
		out := make([]string, len(list))
		for i, m := range list {
			out[i] = m.QontakID
		}
		return out
	}
	cases := []struct {
		provider, query string
		want            []string
	}{
		{"", "invoice", []string{"q3", "q1"}},
		{p.ID, "invoice", []string{"q1"}},
		{"", "parcel", []string{"q2"}},
		{"", "santoso", []string{"q2", "q1"}},
		{"", "8002", []string{"q3"}},
		{"", "50%", []string{"q3"}},
		{"", "di_sa", nil}, // _ is literal: "di sa" in Budi Santoso does not match
		{"", "nothing like it", nil},
	}
	for _, c := range cases {
		got, err := s.SearchChatMessages(ctx, storetest.TenantA, c.provider, c.query, 10)
		if err != nil {
			t.Fatalf("%q: %v", c.query, err)
		}
		if g := ids(got); !slices.Equal(g, c.want) {
			t.Errorf("search %q (provider %q) = %v, want %v", c.query, c.provider, g, c.want)
		}
		for _, m := range got {
			if m.ConversationID == "" {
				t.Errorf("%q: a hit without its conversation", c.query)
			}
		}
	}
	if got, _ := s.SearchChatMessages(ctx, storetest.TenantB, "", "invoice", 10); len(got) != 0 {
		t.Errorf("tenant B found %d", len(got))
	}
}
