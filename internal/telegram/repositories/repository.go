// Package repositories stores Telegram bots, uploaded media, sends,
// deliveries and the inbox.
package repositories

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/telegram/entities"
)

// ErrIdempotencyKeyTaken is returned when a send with the same tenant and
// idempotency key is already stored.
var ErrIdempotencyKeyTaken = errors.New("telegram: idempotency key already used")

// ErrBotNameTaken is returned when a tenant already has a bot of that name.
var ErrBotNameTaken = errors.New("telegram: a Telegram bot with this name already exists")

// ChatInfo is what is known about a chat when a message is recorded in it.
type ChatInfo struct {
	TenantID string
	BotID    string
	// ConversationID is the id a new conversation gets; an existing one
	// keeps its own.
	ConversationID string
	ChatID         string
	ChatType       string
	Title          string
	Username       string
}

// Edit is a change to a message already recorded: Telegram's
// edited_message.
type Edit struct {
	TenantID   string
	BotID      string
	ChatID     string
	ExternalID string
	Text       string
	At         time.Time
}

// Repository is everything Telegram stores. Implementations seal the bot
// token on the way in and open it on the way out.
//
// Every method that takes a tenant is scoped to it. The others serve the
// worker and the webhook receiver, which work across tenants.
type Repository interface {
	ListBots(ctx context.Context, tenantID string) ([]*entities.Bot, error)
	// GetBot returns nil when there is none.
	GetBot(ctx context.Context, tenantID, id string, withToken bool) (*entities.Bot, error)
	// BotByID is the worker's and the webhook's read, with the token.
	BotByID(ctx context.Context, id string) (*entities.Bot, error)
	CreateBot(ctx context.Context, b *entities.Bot) error
	// UpdateBot keeps the stored token when b.Token is empty.
	UpdateBot(ctx context.Context, b *entities.Bot) error
	// DeleteBot deletes the bot, its media and its inbox. Sends and
	// deliveries stay for the report until retention removes them.
	DeleteBot(ctx context.Context, tenantID, id string) (bool, error)
	SetBotHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	// SetWebhook records the webhook's secret hash, or clears it with "".
	SetWebhook(ctx context.Context, tenantID, id, secretHash, baseURL string, at time.Time) error

	CreateMedia(ctx context.Context, m *entities.Media) error
	// GetMedia returns nil when there is none; withContent reads the bytes.
	GetMedia(ctx context.Context, tenantID, id string, withContent bool) (*entities.Media, error)
	// SetMediaFileID records Telegram's id for an uploaded file.
	SetMediaFileID(ctx context.Context, id, fileID string) error

	// CreateMessage stores a send and its deliveries in one transaction.
	CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error
	MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	// SetMessageFileID records Telegram's id for a send's uploaded file, so
	// the send's other deliveries reuse it.
	SetMessageFileID(ctx context.Context, id, fileID string) error
	ListMessages(ctx context.Context, tenantID, botID string, limit int, before time.Time) ([]*entities.Message, error)
	DeliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error)

	// ClaimDue takes up to limit deliveries that are due and unclaimed, or
	// whose claim is older than lease.
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Delivery, error)
	// Begin renews d's claim and marks a call to Telegram under way,
	// provided the claim is still d.ClaimToken. It reports whether it was:
	// when not, another worker took the delivery and it must not be sent.
	Begin(ctx context.Context, d *entities.Delivery, now time.Time) (bool, error)
	// Finish writes an attempt's result and releases the claim, provided the
	// claim is still d.ClaimToken. It reports whether it was.
	Finish(ctx context.Context, d *entities.Delivery) (bool, error)
	// Requeue queues failed deliveries again.
	Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error)

	ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	CountDeliveries(ctx context.Context, tenantID, botID string, from, to time.Time) (entities.Counts, error)

	// RecordMessage adds a message to its chat's conversation, creating the
	// conversation if need be. A message already recorded (same external
	// id) is not added again; added says which happened.
	RecordMessage(ctx context.Context, chat ChatInfo, m *entities.ChatMessage) (conv *entities.Conversation, added bool, err error)
	// EditMessage changes a recorded message's text and marks it edited. It
	// returns the message, or nil when none matches or the edit is one
	// already recorded (a repeat, or older than the last one).
	EditMessage(ctx context.Context, e Edit) (*entities.ChatMessage, error)
	// SetMemberStatus records the bot's standing in a chat, creating the
	// conversation if need be, and returns the conversation as it was
	// before (nil if new) and after.
	SetMemberStatus(ctx context.Context, chat ChatInfo, status string, at time.Time) (before, after *entities.Conversation, err error)
	// MoveChat follows a group that became a supergroup to its new id.
	MoveChat(ctx context.Context, botID, fromChatID, toChatID string) error
	ListConversations(ctx context.Context, tenantID, botID, query string, limit int, before time.Time) ([]*entities.Conversation, error)
	// SearchChatMessages finds messages whose text, or whose chat's title or
	// username, holds query, newest first. conversationID narrows it to
	// one chat (and then only the text is matched); botID to one bot.
	SearchChatMessages(ctx context.Context, tenantID, botID, conversationID, query string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	GetConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error)
	ListChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	GetChatMessage(ctx context.Context, tenantID, id string) (*entities.ChatMessage, error)
	MarkConversationRead(ctx context.Context, tenantID, id string) error

	// Prune deletes sends, deliveries and chat messages created before
	// before, conversations with nothing left, and uploaded media created
	// before mediaBefore.
	Prune(ctx context.Context, before, mediaBefore time.Time) (int64, error)
}
