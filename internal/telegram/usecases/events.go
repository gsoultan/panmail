package usecases

import (
	"context"
	"log/slog"
	"sync"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/telegram/entities"
)

// Notifier queues a webhook notification. The durable webhook worker is one.
type Notifier interface {
	Enqueue(tenantID string, event panmailv1.WebhookTriggerEvent, payload any)
}

// SubscribedFunc reports whether a tenant has an active webhook for event.
type SubscribedFunc func(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) (bool, error)

// SendEvent is the data of TELEGRAM_SENT and TELEGRAM_FAILED: one chat of a
// send.
type SendEvent struct {
	MessageID         string            `json:"message_id"`
	DeliveryID        string            `json:"delivery_id"`
	BotID             string            `json:"bot_id"`
	ChatID            string            `json:"chat_id"`
	ChatName          string            `json:"chat_name,omitempty"`
	Type              string            `json:"type"`
	Outcome           string            `json:"outcome"`
	Failure           string            `json:"failure,omitempty"`
	TelegramMessageID int64             `json:"telegram_message_id,omitempty"`
	Attempts          int               `json:"attempts,omitempty"`
	ErrorMessage      string            `json:"error_message,omitempty"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// InboundEvent is the data of TELEGRAM_MESSAGE_RECEIVED: a message, an edit
// of one, or a press of an inline button (type "callback", with its data in
// callback_data).
type InboundEvent struct {
	BotID             string `json:"bot_id"`
	ConversationID    string `json:"conversation_id"`
	MessageID         string `json:"message_id"`
	ChatID            string `json:"chat_id"`
	ChatType          string `json:"chat_type"`
	ChatTitle         string `json:"chat_title,omitempty"`
	FromID            int64  `json:"from_id,omitempty"`
	FromName          string `json:"from_name,omitempty"`
	FromUsername      string `json:"from_username,omitempty"`
	Type              string `json:"type"`
	Text              string `json:"text,omitempty"`
	CallbackData      string `json:"callback_data,omitempty"`
	TelegramMessageID int64  `json:"telegram_message_id,omitempty"`
	ReplyToMessageID  int64  `json:"reply_to_message_id,omitempty"`
	HasFile           bool   `json:"has_file,omitempty"`
	FileName          string `json:"file_name,omitempty"`
	MimeType          string `json:"mime_type,omitempty"`
	Edited            bool   `json:"edited,omitempty"`
	ReceivedAt        int64  `json:"received_at"`
}

// ChatStatusEvent is the data of TELEGRAM_CHAT_STATUS: the bot's standing in
// a chat changed.
type ChatStatusEvent struct {
	BotID          string `json:"bot_id"`
	ConversationID string `json:"conversation_id"`
	ChatID         string `json:"chat_id"`
	ChatType       string `json:"chat_type"`
	ChatTitle      string `json:"chat_title,omitempty"`
	OldStatus      string `json:"old_status,omitempty"`
	NewStatus      string `json:"new_status"`
	// Blocked: the bot can no longer write here.
	Blocked  bool   `json:"blocked"`
	ByID     int64  `json:"by_id,omitempty"`
	ByName   string `json:"by_name,omitempty"`
	ChangeAt int64  `json:"changed_at"`
}

// BotHealthEvent is the data of PROVIDER_UNHEALTHY and PROVIDER_RECOVERED,
// as the other channels send them.
type BotHealthEvent struct {
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	Channel      string `json:"channel"`
	Health       string `json:"health"`
	Since        int64  `json:"since"`
	Reason       string `json:"reason,omitempty"`
}

// OutcomeName is an outcome as the API and webhooks spell it.
func OutcomeName(o entities.Outcome) string {
	switch o {
	case entities.OutcomeQueued:
		return "QUEUED"
	case entities.OutcomeSent:
		return "SENT"
	case entities.OutcomeRetrying:
		return "RETRYING"
	case entities.OutcomeFailed:
		return "FAILED"
	}
	return "UNSPECIFIED"
}

// FailureName is a failure as webhooks spell it.
func FailureName(f entities.Failure) string {
	switch f {
	case entities.FailureBlocked:
		return "BLOCKED"
	case entities.FailureChatNotFound:
		return "CHAT_NOT_FOUND"
	case entities.FailureNotAMember:
		return "NOT_A_MEMBER"
	case entities.FailureDeactivated:
		return "DEACTIVATED"
	case entities.FailureBadRequest:
		return "BAD_REQUEST"
	case entities.FailureUnauthorized:
		return "UNAUTHORIZED"
	case entities.FailureUnknown:
		return "UNKNOWN"
	case entities.FailureGaveUp:
		return "GAVE_UP"
	}
	return ""
}

func deliveryEvent(d *entities.Delivery, m *entities.Message) SendEvent {
	e := SendEvent{
		MessageID: d.MessageID, DeliveryID: d.ID, BotID: d.BotID, ChatID: d.ChatID, ChatName: d.ChatName,
		Outcome: OutcomeName(d.Outcome), Failure: FailureName(d.Failure),
		TelegramMessageID: d.TelegramMessageID, Attempts: d.Attempts, ErrorMessage: d.ErrorText,
	}
	if m != nil {
		e.Type, e.Metadata = m.Content.Type, m.Metadata
	}
	return e
}

// subscriptionTTL is how long a "does this tenant want this event" answer
// is reused.
const subscriptionTTL = 30 * time.Second

// maxSubscriptionEntries bounds the cache; past it, it is cleared.
const maxSubscriptionEntries = 100_000

type subKey struct {
	tenantID string
	event    panmailv1.WebhookTriggerEvent
}

type subEntry struct {
	yes bool
	at  time.Time
}

// events raises Telegram webhooks, asking the database whether anyone
// listens at most once per tenant and event every subscriptionTTL.
type events struct {
	notifier   Notifier
	subscribed SubscribedFunc
	now        func() time.Time

	mu    sync.Mutex
	cache map[subKey]subEntry
}

func newEvents(n Notifier, s SubscribedFunc) *events {
	return &events{notifier: n, subscribed: s, now: time.Now, cache: map[subKey]subEntry{}}
}

func (e *events) wants(ctx context.Context, tenantID string, ev panmailv1.WebhookTriggerEvent) bool {
	if e == nil || e.notifier == nil {
		return false
	}
	if e.subscribed == nil {
		return true
	}
	k := subKey{tenantID, ev}
	now := e.now()
	e.mu.Lock()
	ent, ok := e.cache[k]
	e.mu.Unlock()
	if ok && now.Sub(ent.at) < subscriptionTTL {
		return ent.yes
	}
	yes, err := e.subscribed(ctx, tenantID, ev)
	if err != nil {
		slog.Warn("telegram: failed to check webhook subscriptions", "tenant_id", tenantID, "event", ev, "error", err)
		return true
	}
	e.mu.Lock()
	if len(e.cache) >= maxSubscriptionEntries {
		clear(e.cache)
	}
	e.cache[k] = subEntry{yes: yes, at: now}
	e.mu.Unlock()
	return yes
}

func (e *events) emit(ctx context.Context, tenantID string, ev panmailv1.WebhookTriggerEvent, payload any) {
	if e.wants(ctx, tenantID, ev) {
		e.notifier.Enqueue(tenantID, ev, payload)
	}
}

// Subscribed adapts a subscription listing, such as the webhook usecase's
// ListActiveByEvent, to a SubscribedFunc.
func Subscribed[T any](list func(context.Context, string, panmailv1.WebhookTriggerEvent) ([]T, error)) SubscribedFunc {
	return func(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) (bool, error) {
		subs, err := list(ctx, tenantID, event)
		return len(subs) > 0, err
	}
}
