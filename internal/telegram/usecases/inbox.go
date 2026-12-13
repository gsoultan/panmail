package usecases

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
)

// maxQuery bounds a search.
const maxQuery = 200

// Inbox takes the bots' webhooks into conversations and answers in them.
type Inbox struct {
	repo    repositories.Repository
	gateway *Gateway
	worker  *Worker
	events  *events
	now     func() time.Time
	newID   func() string
}

// NewInbox builds the usecase. notifier and subscribed may be nil, which
// raises no webhooks.
func NewInbox(repo repositories.Repository, gateway *Gateway, worker *Worker, notifier Notifier, subscribed SubscribedFunc) *Inbox {
	return &Inbox{
		repo: repo, gateway: gateway, worker: worker, events: newEvents(notifier, subscribed),
		now: time.Now, newID: func() string { return uuid.New().String() },
	}
}

// --- webhook ----------------------------------------------------------------

// HandleWebhook takes one update for a bot. secret is the header Telegram
// sent. The answer is the body to return: a Bot API call Telegram makes on
// the bot's behalf, such as acknowledging a button press, or nil.
func (u *Inbox) HandleWebhook(ctx context.Context, botID, secret string, body []byte) ([]byte, error) {
	if _, err := uuid.Parse(botID); err != nil || secret == "" {
		return nil, ErrWebhookRefused
	}
	b, err := u.repo.BotByID(ctx, botID)
	if err != nil {
		return nil, err
	}
	if b == nil || b.WebhookSecretHash == "" ||
		subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(b.WebhookSecretHash)) != 1 {
		return nil, ErrWebhookRefused
	}
	var up botapi.Update
	if err := json.Unmarshal(body, &up); err != nil {
		return nil, invalid("the update is not JSON: %v", err)
	}
	switch {
	case up.Message != nil:
		return nil, u.inbound(ctx, b, up.Message)
	case up.ChannelPost != nil:
		return nil, u.inbound(ctx, b, up.ChannelPost)
	case up.EditedMessage != nil:
		return nil, u.edited(ctx, b, up.EditedMessage)
	case up.EditedChannelPost != nil:
		return nil, u.edited(ctx, b, up.EditedChannelPost)
	case up.CallbackQuery != nil:
		return u.callback(ctx, b, up.CallbackQuery)
	case up.MyChatMember != nil:
		return nil, u.memberChange(ctx, b, up.MyChatMember)
	}
	return nil, nil
}

func chatInfo(b *entities.Bot, c botapi.Chat, newID string) repositories.ChatInfo {
	return repositories.ChatInfo{
		TenantID: b.TenantID, BotID: b.ID, ConversationID: newID,
		ChatID: c.Key(), ChatType: c.Type, Title: c.Label(), Username: c.Username,
	}
}

func sender(m *botapi.Message) (name, username string, id int64) {
	switch {
	case m.From != nil:
		return m.From.Name(), m.From.Username, m.From.ID
	case m.SenderChat != nil:
		return m.SenderChat.Label(), m.SenderChat.Username, m.SenderChat.ID
	}
	return m.Chat.Label(), m.Chat.Username, 0
}

func (u *Inbox) inbound(ctx context.Context, b *entities.Bot, m *botapi.Message) error {
	if m.MigrateToChatID != 0 {
		return u.repo.MoveChat(ctx, b.ID, m.Chat.Key(), strconv.FormatInt(m.MigrateToChatID, 10))
	}
	kind, text := m.Kind(), m.Body()
	if kind == "other" && text == "" {
		// A service message: a member joined, a title changed, a pin.
		return nil
	}
	at := time.Unix(m.Date, 0).UTC()
	if m.Date == 0 {
		at = u.now().UTC()
	}
	name, username, fromID := sender(m)
	cm := &entities.ChatMessage{
		ID: u.newID(), TenantID: b.TenantID, ExternalID: strconv.FormatInt(m.MessageID, 10),
		TelegramMessageID: m.MessageID, Direction: entities.DirectionInbound,
		SenderName: name, SenderUsername: username, Type: kind, Text: text,
		CreatedAt: at, UpdatedAt: at,
	}
	if f, ok := m.File(); ok {
		cm.FileID, cm.FileName, cm.MimeType, cm.FileSize = f.FileID, f.FileName, f.MimeType, f.FileSize
	}
	if m.ReplyToMessage != nil {
		cm.ReplyToMessageID = m.ReplyToMessage.MessageID
	}
	conv, added, err := u.repo.RecordMessage(ctx, chatInfo(b, m.Chat, u.newID()), cm)
	if err != nil || !added {
		return err
	}
	u.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED,
		inboundEvent(b, conv, cm, fromID, ""))
	return nil
}

func inboundEvent(b *entities.Bot, conv *entities.Conversation, cm *entities.ChatMessage, fromID int64, data string) InboundEvent {
	return InboundEvent{
		BotID: b.ID, ConversationID: conv.ID, MessageID: cm.ID, ChatID: conv.ChatID, ChatType: conv.ChatType,
		ChatTitle: conv.Title, FromID: fromID, FromName: cm.SenderName, FromUsername: cm.SenderUsername,
		Type: cm.Type, Text: cm.Text, CallbackData: data, TelegramMessageID: cm.TelegramMessageID,
		ReplyToMessageID: cm.ReplyToMessageID, HasFile: cm.FileID != "", FileName: cm.FileName,
		MimeType: cm.MimeType, Edited: cm.Edited, ReceivedAt: cm.CreatedAt.Unix(),
	}
}

func (u *Inbox) edited(ctx context.Context, b *entities.Bot, m *botapi.Message) error {
	at := time.Unix(m.EditDate, 0).UTC()
	if m.EditDate == 0 {
		at = u.now().UTC()
	}
	cm, err := u.repo.EditMessage(ctx, repositories.Edit{
		TenantID: b.TenantID, BotID: b.ID, ChatID: m.Chat.Key(),
		ExternalID: strconv.FormatInt(m.MessageID, 10), Text: m.Body(), At: at,
	})
	if err != nil || cm == nil {
		return err
	}
	conv, err := u.repo.GetConversation(ctx, b.TenantID, cm.ConversationID)
	if err != nil || conv == nil {
		return err
	}
	_, _, fromID := sender(m)
	u.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED,
		inboundEvent(b, conv, cm, fromID, ""))
	return nil
}

func (u *Inbox) callback(ctx context.Context, b *entities.Bot, q *botapi.CallbackQuery) ([]byte, error) {
	// Telegram shows a spinner on the button until the press is answered.
	answer, _ := json.Marshal(map[string]string{"method": "answerCallbackQuery", "callback_query_id": q.ID})
	if q.Message == nil {
		return answer, nil
	}
	at := u.now().UTC()
	cm := &entities.ChatMessage{
		ID: u.newID(), TenantID: b.TenantID, ExternalID: "cb:" + q.ID, Direction: entities.DirectionInbound,
		SenderName: q.From.Name(), SenderUsername: q.From.Username, Type: "callback", Text: q.Data,
		ReplyToMessageID: q.Message.MessageID, CreatedAt: at, UpdatedAt: at,
	}
	conv, added, err := u.repo.RecordMessage(ctx, chatInfo(b, q.Message.Chat, u.newID()), cm)
	if err != nil {
		return nil, err
	}
	if added {
		u.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED,
			inboundEvent(b, conv, cm, q.From.ID, q.Data))
	}
	return answer, nil
}

func (u *Inbox) memberChange(ctx context.Context, b *entities.Bot, c *botapi.ChatMemberUpdated) error {
	at := time.Unix(c.Date, 0).UTC()
	if c.Date == 0 {
		at = u.now().UTC()
	}
	before, after, err := u.repo.SetMemberStatus(ctx, chatInfo(b, c.Chat, u.newID()), c.NewChatMember.Status, at)
	if err != nil {
		return err
	}
	if before != nil && before.MemberStatus == after.MemberStatus {
		return nil
	}
	e := ChatStatusEvent{
		BotID: b.ID, ConversationID: after.ID, ChatID: after.ChatID, ChatType: after.ChatType,
		ChatTitle: after.Title, OldStatus: c.OldChatMember.Status, NewStatus: after.MemberStatus,
		Blocked: after.Blocked(), ByID: c.From.ID, ByName: c.From.Name(), ChangeAt: at.Unix(),
	}
	u.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS, e)
	return nil
}

// --- reading ----------------------------------------------------------------

func checkQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if len(q) > maxQuery {
		return "", invalid("a search is at most %d bytes", maxQuery)
	}
	return q, nil
}

// Conversations lists chats, most recent first; query matches a chat's
// title or username.
func (u *Inbox) Conversations(ctx context.Context, tenantID, botID, query string, size int, before time.Time) ([]*entities.Conversation, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	q, err := checkQuery(query)
	if err != nil {
		return nil, err
	}
	return u.repo.ListConversations(ctx, tenantID, botID, q, n, before)
}

func (u *Inbox) conversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error) {
	c, err := u.repo.GetConversation(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrConversationNotFound
	}
	return c, nil
}

// Messages is a chat's history, newest first; query searches its text.
func (u *Inbox) Messages(ctx context.Context, tenantID, conversationID string, size int, before time.Time, query string) (*entities.Conversation, []*entities.ChatMessage, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, nil, err
	}
	q, err := checkQuery(query)
	if err != nil {
		return nil, nil, err
	}
	conv, err := u.conversation(ctx, tenantID, conversationID)
	if err != nil {
		return nil, nil, err
	}
	var ms []*entities.ChatMessage
	if q != "" {
		ms, err = u.repo.SearchChatMessages(ctx, tenantID, "", conversationID, q, n, before)
	} else {
		ms, err = u.repo.ListChatMessages(ctx, tenantID, conversationID, n, before)
	}
	return conv, ms, err
}

// Hit is a search result: a message and its chat.
type Hit struct {
	Message      *entities.ChatMessage
	Conversation *entities.Conversation
}

// Search finds messages across a bot's chats, or all bots', newest first.
func (u *Inbox) Search(ctx context.Context, tenantID, botID, query string, size int) ([]Hit, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	q, err := checkQuery(query)
	if err != nil {
		return nil, err
	}
	if q == "" {
		return nil, invalid("give something to search for")
	}
	ms, err := u.repo.SearchChatMessages(ctx, tenantID, botID, "", q, n, time.Time{})
	if err != nil {
		return nil, err
	}
	convs := map[string]*entities.Conversation{}
	hits := make([]Hit, 0, len(ms))
	for _, m := range ms {
		c, ok := convs[m.ConversationID]
		if !ok {
			if c, err = u.repo.GetConversation(ctx, tenantID, m.ConversationID); err != nil {
				return nil, err
			}
			convs[m.ConversationID] = c
		}
		if c != nil {
			hits = append(hits, Hit{Message: m, Conversation: c})
		}
	}
	return hits, nil
}

// MarkRead clears a chat's unread count.
func (u *Inbox) MarkRead(ctx context.Context, tenantID, id string) error {
	if _, err := u.conversation(ctx, tenantID, id); err != nil {
		return err
	}
	return u.repo.MarkConversationRead(ctx, tenantID, id)
}

// File is a downloaded file.
type File struct {
	Name        string
	ContentType string
	Content     []byte
}

// Download fetches a chat message's file from Telegram, which serves bots
// files up to 20 MB.
func (u *Inbox) Download(ctx context.Context, tenantID, id string) (*File, error) {
	m, err := u.repo.GetChatMessage(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrChatMessageNotFound
	}
	if m.FileID == "" {
		return nil, ErrNoFile
	}
	if m.FileSize > botapi.MaxDownload {
		return nil, invalid("Telegram lets a bot download files of at most %d MB; this one is larger", botapi.MaxDownload>>20)
	}
	conv, err := u.conversation(ctx, tenantID, m.ConversationID)
	if err != nil {
		return nil, err
	}
	b, err := u.repo.GetBot(ctx, tenantID, conv.BotID, true)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrBotNotFound
	}
	c, err := u.gateway.Client(b)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f, err := c.GetFile(ctx, m.FileID)
	if err != nil {
		return nil, &TelegramError{Err: err}
	}
	if f.FileSize > botapi.MaxDownload {
		return nil, invalid("Telegram lets a bot download files of at most %d MB; this one is larger", botapi.MaxDownload>>20)
	}
	content, ct, err := c.Download(ctx, f.FilePath, botapi.MaxDownload)
	if err != nil {
		return nil, &TelegramError{Err: err}
	}
	name := m.FileName
	if name == "" {
		name = fileName(m, f.FilePath)
	}
	if m.MimeType != "" {
		ct = m.MimeType
	}
	if ct == "" || ct == "application/octet-stream" {
		ct = "application/octet-stream"
	}
	return &File{Name: name, ContentType: ct, Content: content}, nil
}

// fileName names a file Telegram sent without one, from its path there.
func fileName(m *entities.ChatMessage, path string) string {
	base := path
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		base = path[i+1:]
	}
	if base == "" {
		base = m.Type
	}
	return "telegram-" + strconv.FormatInt(m.TelegramMessageID, 10) + "-" + base
}

// --- replying ---------------------------------------------------------------

// Reply sends into a chat now and adds the message to its history. Unlike a
// send, it is not queued: Telegram's answer, or its refusal, comes back to
// the caller.
func (u *Inbox) Reply(ctx context.Context, tenantID, conversationID string, content entities.Content, replyTo int64) (*entities.ChatMessage, error) {
	conv, err := u.conversation(ctx, tenantID, conversationID)
	if err != nil {
		return nil, err
	}
	if conv.Blocked() {
		return nil, ErrChatBlocked
	}
	if err := checkContent(&content); err != nil {
		return nil, err
	}
	if replyTo < 0 {
		return nil, invalid("reply_to_message_id must be a Telegram message id")
	}
	b, err := u.repo.GetBot(ctx, tenantID, conv.BotID, true)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrBotNotFound
	}
	c, err := u.gateway.Client(b)
	if err != nil {
		return nil, err
	}
	o := outgoing(conv.ChatID, content)
	o.ReplyTo = replyTo
	var md *entities.Media
	if content.MediaID != "" {
		if md, err = u.repo.GetMedia(ctx, tenantID, content.MediaID, true); err != nil {
			return nil, err
		}
		if md == nil || md.BotID != b.ID {
			return nil, ErrMediaNotFound
		}
		if content.Type == "photo" && md.Size > maxPhoto {
			return nil, invalid("a photo is at most %d MB; send the file as a document", maxPhoto>>20)
		}
		if md.FileID != "" {
			o.FileID = md.FileID
		} else {
			o.Upload = &botapi.Upload{Name: md.FileName, ContentType: md.ContentType, Content: md.Content}
		}
	}
	if u.worker != nil && !u.worker.wait(ctx, b) {
		return nil, ctx.Err()
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	sent, err := c.Send(cctx, o)
	if err != nil {
		v := classify(err)
		wctx := context.WithoutCancel(ctx)
		switch {
		case v.credential && u.worker != nil:
			u.worker.markUnhealthy(wctx, b, v.text)
		case v.failure == entities.FailureBlocked || v.failure == entities.FailureDeactivated:
			if u.worker != nil {
				u.worker.recordBlocked(wctx, &entities.Delivery{TenantID: tenantID, BotID: b.ID, ChatID: conv.ChatID})
			}
		case v.migrateTo != 0:
			_ = u.repo.MoveChat(wctx, b.ID, conv.ChatID, strconv.FormatInt(v.migrateTo, 10))
			return nil, &TelegramError{Err: errors.New("the group became a supergroup; open the chat again and reply there")}
		}
		return nil, &TelegramError{Err: err}
	}
	wctx := context.WithoutCancel(ctx)
	now := u.now().UTC()
	cm := &entities.ChatMessage{
		ID: u.newID(), TenantID: tenantID, ConversationID: conv.ID,
		ExternalID: strconv.FormatInt(sent.MessageID, 10), TelegramMessageID: sent.MessageID,
		Direction: entities.DirectionOutbound, SenderName: b.FirstName, SenderUsername: b.Username,
		Type: content.Type, Text: content.Text, ReplyToMessageID: replyTo,
		Outcome: entities.OutcomeSent, CreatedAt: now, UpdatedAt: now,
	}
	if f, ok := sent.File(); ok {
		cm.FileID, cm.FileName, cm.MimeType, cm.FileSize = f.FileID, f.FileName, f.MimeType, f.FileSize
		if md != nil {
			cm.FileName = md.FileName
			if md.FileID == "" {
				if err := u.repo.SetMediaFileID(wctx, md.ID, f.FileID); err != nil {
					slog.Error("telegram: failed to record a file id", "media_id", md.ID, "error", err)
				}
			}
		}
	}
	if b.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.markHealthy(wctx, b)
	}
	if _, _, err := u.repo.RecordMessage(wctx, chatInfo(b, sent.Chat, u.newID()), cm); err != nil {
		return nil, err
	}
	return cm, nil
}
