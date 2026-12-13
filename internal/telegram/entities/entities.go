// Package entities holds the Telegram feature's types: bots, uploaded media,
// sends, deliveries, and the inbox's conversations and messages.
//
// The numeric values of Outcome, Failure, Direction and Health are the
// protobuf enum numbers and what the database stores.
package entities

import (
	"time"
	"unicode/utf8"
)

// Outcome is where a delivery stands. Values match panmailv1.TelegramOutcome.
type Outcome int16

const (
	OutcomeUnspecified Outcome = 0
	OutcomeQueued      Outcome = 1
	OutcomeSent        Outcome = 2
	OutcomeRetrying    Outcome = 3
	OutcomeFailed      Outcome = 4
)

// Final reports whether nothing more will happen to the delivery on its own.
func (o Outcome) Final() bool { return o == OutcomeSent || o == OutcomeFailed }

// Failure is why a delivery failed. Values match panmailv1.TelegramFailure.
type Failure int16

const (
	FailureNone         Failure = 0
	FailureBlocked      Failure = 1
	FailureChatNotFound Failure = 2
	FailureNotAMember   Failure = 3
	FailureDeactivated  Failure = 4
	FailureBadRequest   Failure = 5
	FailureUnauthorized Failure = 6
	FailureUnknown      Failure = 7
	FailureGaveUp       Failure = 8
)

// Direction says which way a chat message went. Values match
// panmailv1.TelegramDirection.
type Direction int16

const (
	DirectionInbound  Direction = 1
	DirectionOutbound Direction = 2
)

// Health is a bot's state. Values match panmailv1.TelegramBotHealth.
type Health int16

const (
	HealthHealthy   Health = 1
	HealthUnhealthy Health = 2
)

// DefaultRatePerSecond stays under Telegram's limit of about 30 messages a
// second to different chats.
const DefaultRatePerSecond = 25

// Bot is one Telegram bot.
type Bot struct {
	ID       string
	TenantID string
	Name     string
	// Token is decrypted; empty on a bot read for display.
	Token string

	TelegramID              int64
	Username                string
	FirstName               string
	CanJoinGroups           bool
	CanReadAllGroupMessages bool

	RateLimitPerSecond int

	WebhookSecretHash  string
	WebhookBaseURL     string
	WebhookConnectedAt time.Time

	Health      Health
	HealthSince time.Time
	HealthNote  string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Rate is the messages a second the bot is allowed.
func (b *Bot) Rate() int {
	if b.RateLimitPerSecond > 0 {
		return b.RateLimitPerSecond
	}
	return DefaultRatePerSecond
}

// Media is an uploaded file.
type Media struct {
	ID          string
	TenantID    string
	BotID       string
	FileName    string
	ContentType string
	Size        int64
	Content     []byte
	FileID      string
	CreatedAt   time.Time
}

// Button is one inline button.
type Button struct {
	Text         string `json:"text"`
	URL          string `json:"url,omitempty"`
	CallbackData string `json:"callback_data,omitempty"`
}

// Content is what a send or a reply says and carries, stored as JSON on a
// send.
type Content struct {
	// Type is text, photo, document, video, audio, voice or animation.
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// ParseMode is "", "HTML" or "MarkdownV2".
	ParseMode          string     `json:"parse_mode,omitempty"`
	MediaURL           string     `json:"media_url,omitempty"`
	MediaID            string     `json:"media_id,omitempty"`
	Buttons            [][]Button `json:"buttons,omitempty"`
	Silent             bool       `json:"silent,omitempty"`
	ProtectContent     bool       `json:"protect_content,omitempty"`
	DisableLinkPreview bool       `json:"disable_link_preview,omitempty"`
}

// Message is one send of one message to one chat or many.
type Message struct {
	ID             string
	TenantID       string
	BotID          string
	IdempotencyKey string
	RequestHash    string
	Name           string
	Content        Content
	// FileName is an uploaded file's name; FileID is Telegram's id for it,
	// once a delivery uploaded it.
	FileName   string
	FileID     string
	Recipients int
	Metadata   map[string]string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Delivery is the message to one chat.
type Delivery struct {
	ID            string
	TenantID      string
	MessageID     string
	BotID         string
	ChatID        string
	ChatName      string
	Outcome       Outcome
	Failure       Failure
	Attempts      int
	NextAttemptAt time.Time
	ClaimToken    string
	// SendingAt is when a call to Telegram for it began; zero when none is
	// under way.
	SendingAt time.Time

	TelegramMessageID int64
	HTTPStatus        int
	ErrorText         string
	SentAt            time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Filter narrows a delivery list.
type Filter struct {
	BotID     string
	MessageID string
	Outcomes  []Outcome
	Failures  []Failure
	ChatID    string
	From      time.Time
	To        time.Time
	Limit     int
	// Before pages: deliveries created before this one.
	BeforeID        string
	BeforeCreatedAt time.Time
}

// Counts is a report's totals.
type Counts struct {
	Total    int64
	Queued   int64
	Retrying int64
	Sent     int64
	Failed   int64
	Blocked  int64
	Received int64
}

// Member statuses Telegram reports for the bot in a chat.
const (
	MemberKicked = "kicked"
	MemberLeft   = "left"
)

// Conversation is one chat the bot is in.
type Conversation struct {
	ID            string
	TenantID      string
	BotID         string
	ChatID        string
	ChatType      string
	Title         string
	Username      string
	MemberStatus  string
	LastInboundAt time.Time
	LastMessageAt time.Time
	LastPreview   string
	Unread        int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Blocked reports whether the bot can no longer write to the chat: the
// person blocked it, or it was removed from the group.
func (c *Conversation) Blocked() bool {
	return c.MemberStatus == MemberKicked || c.MemberStatus == MemberLeft
}

// ChatMessage is one message of a conversation.
type ChatMessage struct {
	ID                string
	TenantID          string
	ConversationID    string
	ExternalID        string
	TelegramMessageID int64
	Direction         Direction
	SenderName        string
	SenderUsername    string
	Type              string
	Text              string
	FileID            string
	FileName          string
	MimeType          string
	FileSize          int64
	ReplyToMessageID  int64
	Edited            bool
	DeliveryID        string
	Outcome           Outcome
	ErrorText         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Preview is a short line for the conversation list.
func (m *ChatMessage) Preview() string {
	s := m.Text
	if s == "" {
		s = "[" + m.Type + "]"
	}
	if !utf8.ValidString(s) {
		s = "[" + m.Type + "]"
	}
	r := []rune(s)
	if len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return s
}
