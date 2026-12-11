package usecases

import (
	"context"
	"log/slog"
	"sync"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/push/entities"
)

// Notifier queues a webhook notification. The durable webhook worker is one.
type Notifier interface {
	Enqueue(tenantID string, event panmailv1.WebhookTriggerEvent, payload any)
}

// SubscribedFunc reports whether a tenant has an active webhook for event.
type SubscribedFunc func(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) (bool, error)

// PushEvent is the data of every PUSH_* webhook.
type PushEvent struct {
	MessageID   string `json:"message_id"`
	DeliveryID  string `json:"delivery_id"`
	ProviderID  string `json:"provider_id"`
	RecipientID string `json:"recipient_id,omitempty"`
	TargetKind  string `json:"target_kind"`
	// Token is the full device token, on token deliveries, so the app can
	// find and delete it without keeping a hash of its own.
	Token         string `json:"token,omitempty"`
	Topic         string `json:"topic,omitempty"`
	Condition     string `json:"condition,omitempty"`
	TargetDisplay string `json:"target_display"`
	Platform      string `json:"platform,omitempty"`
	Outcome       string `json:"outcome"`
	Attempts      int    `json:"attempts"`
	ErrorCode     string `json:"error_code,omitempty"`
	ErrorMessage  string `json:"error_message,omitempty"`
	Blame         string `json:"blame,omitempty"`
	FCMMessageID  string `json:"fcm_message_id,omitempty"`
	// NextAttemptAt is when a retrying delivery goes again, in Unix seconds.
	NextAttemptAt       int64             `json:"next_attempt_at,omitempty"`
	SkippedKnownInvalid bool              `json:"skipped_known_invalid,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
}

// ProviderHealthEvent is the data of PROVIDER_UNHEALTHY and
// PROVIDER_RECOVERED.
type ProviderHealthEvent struct {
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	Channel      string `json:"channel"`
	Health       string `json:"health"`
	Since        int64  `json:"since"`
	Reason       string `json:"reason,omitempty"`
}

// eventFor is the webhook a delivery's outcome raises.
func eventFor(o entities.Outcome) panmailv1.WebhookTriggerEvent {
	switch o {
	case entities.OutcomeAccepted:
		return panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED
	case entities.OutcomeRetrying:
		return panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING
	case entities.OutcomeInvalidToken:
		return panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID
	case entities.OutcomeRejected, entities.OutcomeFailed, entities.OutcomeProviderError:
		return panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED
	}
	return panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_UNSPECIFIED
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
	case entities.OutcomeInvalidToken:
		return "INVALID_TOKEN"
	case entities.OutcomeRejected:
		return "REJECTED"
	case entities.OutcomeFailed:
		return "FAILED"
	case entities.OutcomeProviderError:
		return "PROVIDER_ERROR"
	}
	return "UNSPECIFIED"
}

// PlatformName is a platform as webhooks spell it.
func PlatformName(p entities.Platform) string {
	switch p {
	case entities.PlatformAndroid:
		return "ANDROID"
	case entities.PlatformIOS:
		return "IOS"
	case entities.PlatformWeb:
		return "WEB"
	}
	return ""
}

func targetKindName(k entities.TargetKind) string {
	switch k {
	case entities.TargetToken:
		return "TOKEN"
	case entities.TargetTopic:
		return "TOPIC"
	case entities.TargetCondition:
		return "CONDITION"
	}
	return ""
}

// newPushEvent describes one delivery's outcome.
func newPushEvent(d *entities.Delivery, target string, metadata map[string]string) PushEvent {
	e := PushEvent{
		MessageID:           d.MessageID,
		DeliveryID:          d.ID,
		ProviderID:          d.ProviderID,
		RecipientID:         d.RecipientID,
		TargetKind:          targetKindName(d.TargetKind),
		TargetDisplay:       d.TargetDisplay,
		Platform:            PlatformName(d.Platform),
		Outcome:             OutcomeName(d.Outcome),
		Attempts:            d.Attempts,
		FCMMessageID:        d.FCMMessageID,
		SkippedKnownInvalid: d.SkippedKnownInvalid,
		Metadata:            metadata,
	}
	switch d.TargetKind {
	case entities.TargetToken:
		e.Token = target
	case entities.TargetTopic:
		e.Topic = target
	case entities.TargetCondition:
		e.Condition = target
	}
	if d.ErrorCode != entities.CodeNone {
		e.ErrorCode = d.ErrorCode.Name()
		e.Blame = string(d.ErrorCode.Blame())
		e.ErrorMessage = d.ErrorText
		if e.ErrorMessage == "" {
			e.ErrorMessage = d.ErrorCode.Text()
		}
	}
	if d.Outcome == entities.OutcomeRetrying {
		e.NextAttemptAt = d.NextAttemptAt.Unix()
	}
	return e
}

// subscriptionTTL is how long a "does this tenant want this event" answer
// is reused. A webhook created now starts receiving push events within it.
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

// events raises push webhooks, but asks the database whether anyone listens
// at most once per tenant and event every subscriptionTTL. A busy tenant
// without a PUSH_ACCEPTED webhook would otherwise cost one query per push.
type events struct {
	notifier   Notifier
	subscribed SubscribedFunc
	now        func() time.Time

	mu    sync.Mutex
	cache map[subKey]subEntry
}

func newEvents(n Notifier, s SubscribedFunc, now func() time.Time) *events {
	return &events{notifier: n, subscribed: s, now: now, cache: map[subKey]subEntry{}}
}

func (e *events) wants(ctx context.Context, tenantID string, ev panmailv1.WebhookTriggerEvent) bool {
	if e == nil || e.notifier == nil || ev == panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_UNSPECIFIED {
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
		slog.Warn("push: failed to check webhook subscriptions", "tenant_id", tenantID, "event", ev, "error", err)
		// Unknown: let the notifier decide, it checks again.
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
