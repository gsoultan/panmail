package usecases

import (
	"context"
	"log/slog"
	"sync"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// Notifier queues a webhook notification. The durable webhook worker is one.
type Notifier interface {
	Enqueue(tenantID string, event panmailv1.WebhookTriggerEvent, payload any)
}

// SubscribedFunc reports whether a tenant has an active webhook for event.
type SubscribedFunc func(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) (bool, error)

// SendEvent is the data of WHATSAPP_ACCEPTED, WHATSAPP_FAILED and
// WHATSAPP_STATUS. A bulk send's ACCEPTED and FAILED carry the send, with
// recipients and no number; everything else carries one recipient.
type SendEvent struct {
	MessageID         string            `json:"message_id"`
	DeliveryID        string            `json:"delivery_id,omitempty"`
	ProviderID        string            `json:"provider_id"`
	Mode              string            `json:"mode"`
	TemplateName      string            `json:"template_name,omitempty"`
	ToNumber          string            `json:"to_number,omitempty"`
	ToName            string            `json:"to_name,omitempty"`
	Recipients        int               `json:"recipients,omitempty"`
	Outcome           string            `json:"outcome"`
	Status            string            `json:"status,omitempty"`
	BroadcastID       string            `json:"broadcast_id,omitempty"`
	WhatsAppMessageID string            `json:"whatsapp_message_id,omitempty"`
	Attempts          int               `json:"attempts,omitempty"`
	ErrorMessage      string            `json:"error_message,omitempty"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// InboundEvent is the data of WHATSAPP_MESSAGE_RECEIVED.
type InboundEvent struct {
	ProviderID     string `json:"provider_id"`
	ConversationID string `json:"conversation_id"`
	MessageID      string `json:"message_id"`
	RoomID         string `json:"room_id"`
	From           string `json:"from"`
	Name           string `json:"name,omitempty"`
	Type           string `json:"type"`
	Text           string `json:"text,omitempty"`
	MediaURL       string `json:"media_url,omitempty"`
	// ReplyBefore is when the 24-hour reply window closes, in Unix seconds.
	ReplyBefore int64 `json:"reply_before"`
	ReceivedAt  int64 `json:"received_at"`
}

// TemplateEvent is the data of WHATSAPP_TEMPLATE_STATUS.
type TemplateEvent struct {
	ProviderID string `json:"provider_id"`
	TemplateID string `json:"template_id"`
	Name       string `json:"name"`
	Language   string `json:"language"`
	Category   string `json:"category,omitempty"`
	Status     string `json:"status"`
}

// ProviderHealthEvent is the data of PROVIDER_UNHEALTHY and
// PROVIDER_RECOVERED, as the push channel sends them.
type ProviderHealthEvent struct {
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
	case entities.OutcomeAccepted:
		return "ACCEPTED"
	case entities.OutcomeRetrying:
		return "RETRYING"
	case entities.OutcomeFailed:
		return "FAILED"
	}
	return "UNSPECIFIED"
}

// StatusName is a WhatsApp status as webhooks spell it.
func StatusName(s entities.Status) string {
	switch s {
	case entities.StatusPending:
		return "PENDING"
	case entities.StatusSent:
		return "SENT"
	case entities.StatusDelivered:
		return "DELIVERED"
	case entities.StatusRead:
		return "READ"
	case entities.StatusFailed:
		return "FAILED"
	}
	return ""
}

func modeName(m entities.Mode) string {
	if m == entities.ModeBulk {
		return "BULK"
	}
	return "DIRECT"
}

func deliveryEvent(d *entities.Delivery, m *entities.Message) SendEvent {
	e := SendEvent{
		MessageID: d.MessageID, DeliveryID: d.ID, ProviderID: d.ProviderID,
		ToNumber: d.ToNumber, ToName: d.ToName,
		Outcome: OutcomeName(d.Outcome), Status: StatusName(d.Status),
		BroadcastID: d.BroadcastID, WhatsAppMessageID: d.WaMessageID,
		Attempts: d.Attempts, ErrorMessage: d.ErrorText, Mode: "DIRECT",
	}
	if m != nil {
		e.Mode, e.TemplateName, e.Metadata = modeName(m.Mode), m.TemplateName, m.Metadata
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

// events raises WhatsApp webhooks, asking the database whether anyone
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
		slog.Warn("whatsapp: failed to check webhook subscriptions", "tenant_id", tenantID, "event", ev, "error", err)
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
