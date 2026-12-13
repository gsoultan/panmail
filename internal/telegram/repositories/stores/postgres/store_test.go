package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
	"github.com/gsoultan/panmail/pkg/secrets"
)

const token = "123456789:AAEexampleexampleexampleexample_abc"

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

func bot(tenant, name string) *entities.Bot {
	return &entities.Bot{
		ID: storetest.ID(tenant + name), TenantID: tenant, Name: name, Token: token,
		TelegramID: 123456789, Username: "acme_bot", FirstName: "Acme",
		Health: entities.HealthHealthy, HealthSince: now, CreatedAt: now, UpdatedAt: now,
	}
}

func newStore(t *testing.T) (repositories.Repository, *entities.Bot) {
	t.Helper()
	s := NewStore(storetest.NewConnection(t), testKeyring(t))
	b := bot(storetest.TenantA, "main")
	if err := s.CreateBot(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	return s, b
}

func TestBotsAreSealedAndStayInTheirTenant(t *testing.T) {
	ctx := context.Background()
	conn := storetest.NewConnection(t)
	s := NewStore(conn, testKeyring(t))

	b := bot(storetest.TenantA, "main")
	if err := s.CreateBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateBot(ctx, bot(storetest.TenantA, "main")); !errors.Is(err, repositories.ErrBotNameTaken) {
		t.Errorf("duplicate name: %v", err)
	}
	var stored string
	if err := conn.GetDB().QueryRow("SELECT credentials FROM telegram_bots WHERE name = $1", "main").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored == "" {
		t.Errorf("token stored as %q, want ciphertext", stored)
	}
	got, err := s.GetBot(ctx, storetest.TenantA, b.ID, false)
	if err != nil || got == nil || got.Token != "" || got.Username != "acme_bot" {
		t.Fatalf("GetBot without token = %+v, %v", got, err)
	}
	if got, err = s.BotByID(ctx, b.ID); err != nil || got.Token != token {
		t.Fatalf("BotByID = %+v, %v", got, err)
	}
	if other, err := s.GetBot(ctx, storetest.TenantB, b.ID, true); err != nil || other != nil {
		t.Errorf("tenant B sees %+v, %v", other, err)
	}
	upd := *b
	upd.Token, upd.Name, upd.RateLimitPerSecond = "", "primary", 5
	if err := s.UpdateBot(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	got, _ = s.BotByID(ctx, b.ID)
	if got.Name != "primary" || got.Token != token || got.Rate() != 5 {
		t.Errorf("after update: %+v", got)
	}
	if err := s.SetWebhook(ctx, storetest.TenantA, b.ID, "hash", "https://panmail.example", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBotHealth(ctx, b.ID, entities.HealthUnhealthy, now, "Unauthorized"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.BotByID(ctx, b.ID)
	if got.WebhookSecretHash != "hash" || !got.WebhookConnectedAt.Equal(now) || got.Health != entities.HealthUnhealthy || got.HealthNote != "Unauthorized" {
		t.Errorf("webhook or health not recorded: %+v", got)
	}
	if n, err := s.(interface {
		RotateSecrets(context.Context) (int, error)
	}).RotateSecrets(ctx); err != nil || n != 0 {
		t.Errorf("rotate on the current key = %d, %v", n, err)
	}
	if ok, err := s.DeleteBot(ctx, storetest.TenantB, b.ID); err != nil || ok {
		t.Errorf("tenant B deleted: %v, %v", ok, err)
	}
	if ok, err := s.DeleteBot(ctx, storetest.TenantA, b.ID); err != nil || !ok {
		t.Errorf("delete: %v, %v", ok, err)
	}
}

func TestStoringATokenNeedsAKey(t *testing.T) {
	s := NewStore(storetest.NewConnection(t), nil)
	if err := s.CreateBot(context.Background(), bot(storetest.TenantA, "x")); !errors.Is(err, ErrNoEncryptionKey) {
		t.Errorf("got %v, want ErrNoEncryptionKey", err)
	}
}

func TestMediaKeepsItsBytesAndFileID(t *testing.T) {
	ctx := context.Background()
	s, b := newStore(t)
	m := &entities.Media{
		ID: storetest.ID("media"), TenantID: b.TenantID, BotID: b.ID, FileName: "invoice.pdf",
		ContentType: "application/pdf", Size: 5, Content: []byte("%PDF-"), CreatedAt: now,
	}
	if err := s.CreateMedia(ctx, m); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMedia(ctx, b.TenantID, m.ID, false)
	if err != nil || got == nil || got.Content != nil || got.Size != 5 || got.FileName != "invoice.pdf" {
		t.Fatalf("without content = %+v, %v", got, err)
	}
	if got, _ = s.GetMedia(ctx, b.TenantID, m.ID, true); string(got.Content) != "%PDF-" {
		t.Errorf("content = %q", got.Content)
	}
	if other, _ := s.GetMedia(ctx, storetest.TenantB, m.ID, true); other != nil {
		t.Error("tenant B sees the file")
	}
	if err := s.SetMediaFileID(ctx, m.ID, "BQACAgIAAx"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetMedia(ctx, b.TenantID, m.ID, false); got.FileID != "BQACAgIAAx" {
		t.Errorf("file id = %q", got.FileID)
	}
	if n, err := s.Prune(ctx, now.Add(-time.Hour), now.Add(time.Hour)); err != nil || n == 0 {
		t.Errorf("prune = %d, %v", n, err)
	}
	if got, _ = s.GetMedia(ctx, b.TenantID, m.ID, false); got != nil {
		t.Error("old media not pruned")
	}
}

func send(b *entities.Bot, key string, chats ...string) (*entities.Message, []*entities.Delivery) {
	m := &entities.Message{
		ID: storetest.ID("msg" + key), TenantID: b.TenantID, BotID: b.ID, IdempotencyKey: key, RequestHash: "h",
		Name: "promo", Content: entities.Content{Type: "text", Text: "Hello", Buttons: [][]entities.Button{{{Text: "Open", URL: "https://example.com"}}}},
		Recipients: len(chats), Metadata: map[string]string{"order": "A-1"}, CreatedAt: now, UpdatedAt: now,
	}
	ds := make([]*entities.Delivery, len(chats))
	for i, c := range chats {
		ds[i] = &entities.Delivery{
			ID: storetest.ID("d" + key + c), TenantID: b.TenantID, MessageID: m.ID, BotID: b.ID, ChatID: c,
			Outcome: entities.OutcomeQueued, NextAttemptAt: now, CreatedAt: now.Add(time.Duration(i) * time.Millisecond), UpdatedAt: now,
		}
	}
	return m, ds
}

func TestSendsAreClaimedOnceAndFinishedByTheirClaim(t *testing.T) {
	ctx := context.Background()
	s, b := newStore(t)
	m, ds := send(b, "k1", "111", "222")
	if err := s.CreateMessage(ctx, m, ds); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateMessage(ctx, m, nil); !errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
		t.Errorf("repeated key: %v", err)
	}
	got, err := s.MessageByKey(ctx, b.TenantID, "k1")
	if err != nil || got == nil || got.Content.Buttons[0][0].URL != "https://example.com" || got.Metadata["order"] != "A-1" {
		t.Fatalf("MessageByKey = %+v, %v", got, err)
	}
	if err := s.SetMessageFileID(ctx, m.ID, "AgACAgIAAx"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetMessage(ctx, b.TenantID, m.ID); got.FileID != "AgACAgIAAx" {
		t.Errorf("file id = %q", got.FileID)
	}

	claimed, err := s.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("claim = %d, %v", len(claimed), err)
	}
	if again, _ := s.ClaimDue(ctx, now, time.Minute, 10); len(again) != 0 {
		t.Errorf("claimed twice: %d", len(again))
	}
	d := claimed[0]
	if ok, err := s.Begin(ctx, d, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("begin = %v, %v", ok, err)
	}
	// A stale claim is taken over, and the delivery shows the call it was in.
	over, err := s.ClaimDue(ctx, now.Add(5*time.Minute), time.Minute, 10)
	if err != nil || len(over) != 2 {
		t.Fatalf("takeover = %d, %v", len(over), err)
	}
	var mid *entities.Delivery
	for _, x := range over {
		if x.ID == d.ID {
			mid = x
		}
	}
	if mid == nil || mid.SendingAt.IsZero() {
		t.Fatalf("the interrupted call is not visible: %+v", mid)
	}
	if ok, _ := s.Begin(ctx, d, now); ok {
		t.Error("the old claim began a call")
	}
	d.Outcome, d.Attempts, d.TelegramMessageID, d.SentAt = entities.OutcomeSent, 1, 42, now
	if ok, _ := s.Finish(ctx, d); ok {
		t.Error("the old claim finished the delivery")
	}
	mid.Outcome, mid.Failure, mid.Attempts, mid.ErrorText = entities.OutcomeFailed, entities.FailureBlocked, 1, "blocked"
	if ok, err := s.Finish(ctx, mid); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	if n, err := s.Requeue(ctx, storetest.TenantB, []string{mid.ID}, now); err != nil || n != 0 {
		t.Errorf("tenant B requeued %d, %v", n, err)
	}
	if n, err := s.Requeue(ctx, b.TenantID, []string{mid.ID}, now); err != nil || n != 1 {
		t.Errorf("requeue = %d, %v", n, err)
	}
	list, err := s.ListDeliveries(ctx, b.TenantID, entities.Filter{MessageID: m.ID, Limit: 10})
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %d, %v", len(list), err)
	}
	for _, x := range list {
		if x.ID == mid.ID && (x.Outcome != entities.OutcomeQueued || !x.SendingAt.IsZero() || x.Attempts != 0) {
			t.Errorf("requeued delivery = %+v", x)
		}
	}
	if only, _ := s.ListDeliveries(ctx, b.TenantID, entities.Filter{ChatID: "222", Limit: 10}); len(only) != 1 {
		t.Errorf("chat filter = %d", len(only))
	}
	page, _ := s.ListDeliveries(ctx, b.TenantID, entities.Filter{Limit: 1})
	rest, _ := s.ListDeliveries(ctx, b.TenantID, entities.Filter{Limit: 10, BeforeCreatedAt: page[0].CreatedAt, BeforeID: page[0].ID})
	if len(page) != 1 || len(rest) != 1 || rest[0].ID == page[0].ID {
		t.Errorf("paging = %d then %d", len(page), len(rest))
	}
	c, err := s.CountDeliveries(ctx, b.TenantID, "", time.Time{}, time.Time{})
	if err != nil || c.Total != 2 || c.Queued != 2 {
		t.Errorf("counts = %+v, %v", c, err)
	}
}

func chat(b *entities.Bot, id, title string) repositories.ChatInfo {
	return repositories.ChatInfo{
		TenantID: b.TenantID, BotID: b.ID, ConversationID: storetest.ID("conv" + id),
		ChatID: id, ChatType: "private", Title: title, Username: "budi",
	}
}

func inbound(b *entities.Bot, ext, text string, at time.Time) *entities.ChatMessage {
	return &entities.ChatMessage{
		ID: storetest.ID("cm" + ext + text), TenantID: b.TenantID, ExternalID: ext, TelegramMessageID: 7,
		Direction: entities.DirectionInbound, SenderName: "Budi", Type: "text", Text: text, CreatedAt: at, UpdatedAt: at,
	}
}

func TestTheInboxRecordsEditsAndSearches(t *testing.T) {
	ctx := context.Background()
	s, b := newStore(t)
	conv, added, err := s.RecordMessage(ctx, chat(b, "111", "Budi Santoso"), inbound(b, "1", "Is my order ready?", now))
	if err != nil || !added || conv.Unread != 1 || conv.LastPreview != "Is my order ready?" {
		t.Fatalf("record = %+v, %v, %v", conv, added, err)
	}
	if _, added, err = s.RecordMessage(ctx, chat(b, "111", "Budi Santoso"), inbound(b, "1", "Is my order ready?", now)); err != nil || added {
		t.Errorf("a repeated update was added again: %v, %v", added, err)
	}
	out := inbound(b, "2", "Your parcel left the warehouse", now.Add(time.Minute))
	out.ID, out.Direction = storetest.ID("out"), entities.DirectionOutbound
	if _, _, err := s.RecordMessage(ctx, chat(b, "111", "Budi Santoso"), out); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RecordMessage(ctx, chat(b, "222", "Siti"), inbound(b, "1", "Halo", now)); err != nil {
		t.Fatal(err)
	}

	edited, err := s.EditMessage(ctx, repositories.Edit{TenantID: b.TenantID, BotID: b.ID, ChatID: "111", ExternalID: "1", Text: "Is order A-1042 ready?", At: now.Add(2 * time.Minute)})
	if err != nil || edited == nil || !edited.Edited || edited.Text != "Is order A-1042 ready?" {
		t.Fatalf("edit = %+v, %v", edited, err)
	}
	// Telegram repeats an update whose answer was lost, and can deliver an
	// older edit after a newer one: neither is recorded as a change.
	if again, err := s.EditMessage(ctx, repositories.Edit{TenantID: b.TenantID, BotID: b.ID, ChatID: "111", ExternalID: "1", Text: "Is order A-1042 ready?", At: now.Add(2 * time.Minute)}); err != nil || again != nil {
		t.Errorf("repeated edit = %+v, %v", again, err)
	}
	if stale, err := s.EditMessage(ctx, repositories.Edit{TenantID: b.TenantID, BotID: b.ID, ChatID: "111", ExternalID: "1", Text: "Is A-1042 ready", At: now.Add(time.Minute)}); err != nil || stale != nil {
		t.Errorf("older edit = %+v, %v", stale, err)
	}
	if later, err := s.EditMessage(ctx, repositories.Edit{TenantID: b.TenantID, BotID: b.ID, ChatID: "111", ExternalID: "1", Text: "Is order A-1042 ready yet?", At: now.Add(3 * time.Minute)}); err != nil || later == nil || later.Text != "Is order A-1042 ready yet?" {
		t.Errorf("newer edit = %+v, %v", later, err)
	}
	if none, err := s.EditMessage(ctx, repositories.Edit{TenantID: b.TenantID, BotID: b.ID, ChatID: "111", ExternalID: "99", Text: "x", At: now}); err != nil || none != nil {
		t.Errorf("edit of an unknown message = %+v, %v", none, err)
	}

	convs, err := s.ListConversations(ctx, b.TenantID, b.ID, "", 10, time.Time{})
	if err != nil || len(convs) != 2 || convs[0].ChatID != "111" {
		t.Fatalf("conversations = %+v, %v", convs, err)
	}
	if found, _ := s.ListConversations(ctx, b.TenantID, b.ID, "siti", 10, time.Time{}); len(found) != 1 {
		t.Errorf("title search found %d", len(found))
	}
	if other, _ := s.ListConversations(ctx, storetest.TenantB, "", "", 10, time.Time{}); len(other) != 0 {
		t.Errorf("tenant B sees %d conversations", len(other))
	}

	hits, err := s.SearchChatMessages(ctx, b.TenantID, b.ID, "", "parcel", 10, time.Time{})
	if err != nil || len(hits) != 1 || hits[0].Direction != entities.DirectionOutbound {
		t.Fatalf("search = %+v, %v", hits, err)
	}
	if hits, _ = s.SearchChatMessages(ctx, b.TenantID, "", "", "A-1042", 10, time.Time{}); len(hits) != 1 {
		t.Errorf("search of the edited text found %d", len(hits))
	}
	if hits, _ = s.SearchChatMessages(ctx, b.TenantID, "", convs[1].ID, "parcel", 10, time.Time{}); len(hits) != 0 {
		t.Errorf("search in the other chat found %d", len(hits))
	}
	if hits, _ = s.SearchChatMessages(ctx, storetest.TenantB, "", "", "parcel", 10, time.Time{}); len(hits) != 0 {
		t.Errorf("tenant B found %d", len(hits))
	}

	msgs, err := s.ListChatMessages(ctx, b.TenantID, convs[0].ID, 10, time.Time{})
	if err != nil || len(msgs) != 2 || msgs[0].Direction != entities.DirectionOutbound {
		t.Fatalf("history = %+v, %v", msgs, err)
	}
	if one, _ := s.GetChatMessage(ctx, b.TenantID, msgs[1].ID); one == nil || one.ConversationID != convs[0].ID {
		t.Errorf("GetChatMessage = %+v", one)
	}
	if err := s.MarkConversationRead(ctx, b.TenantID, convs[0].ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetConversation(ctx, b.TenantID, convs[0].ID); c.Unread != 0 {
		t.Errorf("unread = %d", c.Unread)
	}
	counts, _ := s.CountDeliveries(ctx, b.TenantID, b.ID, time.Time{}, time.Time{})
	if counts.Received != 2 {
		t.Errorf("received = %d, want 2", counts.Received)
	}

	before, after, err := s.SetMemberStatus(ctx, chat(b, "111", "Budi Santoso"), entities.MemberKicked, now)
	if err != nil || before == nil || before.Blocked() || !after.Blocked() {
		t.Fatalf("member status = %+v -> %+v, %v", before, after, err)
	}
	before, after, err = s.SetMemberStatus(ctx, chat(b, "-100", "Group"), "member", now)
	if err != nil || before != nil || after == nil || after.MemberStatus != "member" {
		t.Fatalf("new chat status = %+v -> %+v, %v", before, after, err)
	}
	if err := s.MoveChat(ctx, b.ID, "-100", "-1001234567890"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetConversation(ctx, b.TenantID, after.ID); c.ChatID != "-1001234567890" {
		t.Errorf("moved chat id = %q", c.ChatID)
	}

	if n, err := s.Prune(ctx, now.Add(time.Hour), now.Add(time.Hour)); err != nil || n == 0 {
		t.Errorf("prune = %d, %v", n, err)
	}
	if left, _ := s.ListChatMessages(ctx, b.TenantID, convs[0].ID, 10, time.Time{}); len(left) != 0 {
		t.Errorf("%d messages left after prune", len(left))
	}
}

func TestDeletingABotTakesItsInbox(t *testing.T) {
	ctx := context.Background()
	s, b := newStore(t)
	conv, _, err := s.RecordMessage(ctx, chat(b, "111", "Budi"), inbound(b, "1", "hi", now))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DeleteBot(ctx, b.TenantID, b.ID); err != nil || !ok {
		t.Fatalf("delete = %v, %v", ok, err)
	}
	if c, _ := s.GetConversation(ctx, b.TenantID, conv.ID); c != nil {
		t.Error("the conversation outlived its bot")
	}
}
