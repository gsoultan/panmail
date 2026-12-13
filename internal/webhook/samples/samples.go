// Package samples builds the example notification a subscriber receives for
// each webhook event.
//
// The data is made of the same types the real producers enqueue -- an
// EmailEvent for the delivery pipeline, the quarantine events for the filter,
// an InboundEmail for inbound mail -- and goes through the same envelope, so a
// sample cannot drift from the real shape without failing to compile or
// visibly changing here.
package samples

import (
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/emailfilter"
	evententities "github.com/gsoultan/panmail/internal/event/repositories/entities"
	pushusecases "github.com/gsoultan/panmail/internal/push/usecases"
	telegramusecases "github.com/gsoultan/panmail/internal/telegram/usecases"
	whatsappusecases "github.com/gsoultan/panmail/internal/whatsapp/usecases"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Fixed identifiers, so the samples read the same on every request and a
// subscriber can tell sample data from real data at a glance.
const (
	sampleMessageID = "00000000-0000-4000-8000-000000000001"
	sampleEventID   = "00000000-0000-4000-8000-000000000002"
	sampleReviewID  = "00000000-0000-4000-8000-000000000003"
	sampleInboundID = "00000000-0000-4000-8000-000000000004"
	sampleRuleID    = "00000000-0000-4000-8000-000000000005"
	sampleProvider  = "00000000-0000-4000-8000-000000000006"
	// samplePushProvider is a push provider's id.
	samplePushProvider = "00000000-0000-4000-8000-000000000007"
	// sampleWhatsAppProvider is a WhatsApp provider's id.
	sampleWhatsAppProvider = "00000000-0000-4000-8000-000000000008"
	sampleConversationID   = "00000000-0000-4000-8000-000000000009"
	// sampleTelegramBot is a Telegram bot's id.
	sampleTelegramBot = "00000000-0000-4000-8000-00000000000d"
)

// Events lists every event a subscription can listen for, in the order the
// enum declares them.
func Events() []panmailv1.WebhookTriggerEvent {
	var events []panmailv1.WebhookTriggerEvent
	for i := 1; ; i++ {
		e := panmailv1.WebhookTriggerEvent(i)
		if _, ok := panmailv1.WebhookTriggerEvent_name[int32(i)]; !ok {
			return events
		}
		events = append(events, e)
	}
}

// Known reports whether event is one a subscription can listen for.
func Known(event panmailv1.WebhookTriggerEvent) bool {
	_, ok := panmailv1.WebhookTriggerEvent_name[int32(event)]
	return ok && event != panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_UNSPECIFIED
}

// Description says in a sentence when the event is sent.
func Description(event panmailv1.WebhookTriggerEvent) string {
	switch event {
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_SENT:
		return "A message was handed to a provider for delivery."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED:
		return "The recipient's mail server accepted the message."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_OPENED:
		return "The recipient opened the message (tracking pixel loaded)."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_CLICKED:
		return "The recipient clicked a tracked link; data.metadata.url is where it led."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_BOUNCED:
		return "The message bounced, hard or soft; data.type says which."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_REJECTED:
		return "A provider refused or dropped the message."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_INBOUND:
		return "An inbound message arrived (or was released from quarantine)."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_HELD:
		return "A filter rule quarantined a message and it is waiting for review."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_RELEASED:
		return "A reviewer released a held message."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_QUARANTINE_REJECTED:
		return "A reviewer refused a held message; it will not be sent or delivered."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_EXPIRED:
		return "A held message reached its retention deadline with nobody having decided."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED:
		return "FCM accepted a push for delivery. FCM does not confirm that the device showed it."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_DELIVERED:
		return "Reserved. FCM does not report delivery to the device, so this is never sent today."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING:
		return "A push failed for a reason that may pass (FCM busy, quota); data.next_attempt_at says when it goes again."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED:
		return "A push will not be delivered: FCM refused it, the provider is misconfigured, or retries ran out. data.blame says whose fix it is."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID:
		return "A device token is dead (app uninstalled or token rotated); data.token is the full token to delete. Panmail stops sending to it."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY:
		return "A push or WhatsApp provider's credentials, or a Telegram bot's token, keep failing; data.channel says which. Its sends are paused until a check passes."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED:
		return "A paused push or WhatsApp provider, or Telegram bot, passed its check; its queued sends resume."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_SENT:
		return "Telegram took a message into one chat of a send; data.telegram_message_id is its id there."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_FAILED:
		return "A Telegram message will not reach a chat: the person blocked the bot, the chat does not exist, Telegram refused it, or retries ran out. data.failure says which."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED:
		return "Someone wrote to one of your Telegram bots, edited a message (data.edited), or pressed one of its buttons (data.type is callback)."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS:
		return "A bot's standing in a chat changed: a person blocked or restarted it, or it was added to or removed from a group (data.new_status)."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED:
		return "Qontak accepted a WhatsApp send: one event per number of a direct send, one for a whole bulk send. WHATSAPP_STATUS reports what WhatsApp did next."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_FAILED:
		return "A WhatsApp send will not go: Qontak refused it, retries ran out, or a bulk send's contact list failed. data.error_message says why."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS:
		return "WhatsApp reported one recipient's message sent, delivered, read or failed (data.status)."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_MESSAGE_RECEIVED:
		return "A customer wrote to one of your WhatsApp numbers. Free replies are allowed until data.reply_before."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_TEMPLATE_STATUS:
		return "Meta approved, rejected or paused a WhatsApp template (data.status)."
	}
	return ""
}

// Data returns the "data" object of a sample notification for event, or nil
// for an event that has none.
func Data(event panmailv1.WebhookTriggerEvent, tenantID string, now time.Time) any {
	now = now.UTC().Truncate(time.Second)
	switch event {
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_SENT:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, nil, "")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED, nil, "")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_OPENED:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_OPENED, nil, "")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_CLICKED:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_CLICKED,
			map[string]any{"url": "https://example.com/pricing"}, "")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_BOUNCED:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_HARD_BOUNCE, nil,
			"550 5.1.1 The email account that you tried to reach does not exist")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_REJECTED:
		return emailEvent(tenantID, now, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_REJECTED, nil,
			"554 5.7.1 Message rejected due to content policy")
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_INBOUND:
		return &panmailv1.InboundEmail{
			Id:       sampleInboundID,
			TenantId: tenantID,
			From:     "customer@example.net",
			To:       []string{"support@example.com"},
			Subject:  "Question about my order",
			BodyText: "Hi, when will my order ship?",
			BodyHtml: "<p>Hi, when will my order ship?</p>",
			Headers: map[string]string{
				"Message-Id": "<sample-1@example.net>",
				"Date":       now.Format(time.RFC1123Z),
			},
			Timestamp: timestamppb.New(now),
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_HELD:
		expires := now.Add(30 * 24 * time.Hour)
		return emailfilter.HeldEvent{
			ID:              sampleReviewID,
			Direction:       string(emailfilter.DirectionOutbound),
			MessageID:       sampleMessageID,
			RuleID:          sampleRuleID,
			RuleName:        "Hold large attachments",
			From:            "billing@example.com",
			Recipients:      []string{"jane@example.org"},
			Subject:         "Your invoice for October",
			SizeBytes:       12_582_912,
			AttachmentCount: 1,
			AttachmentNames: []string{"invoice-october.pdf"},
			Matched: []emailfilter.MatchedCondition{
				{Field: string(emailfilter.FieldTotalAttachmentSize), Operator: string(emailfilter.OpGreaterOrEqual), Number: 10_485_760},
			},
			HeldAt:    now,
			ExpiresAt: &expires,
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_RELEASED:
		o := outcome(now)
		o.ReviewedBy = "reviewer@example.com"
		o.Note = "Expected invoice, safe to send"
		return o
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_QUARANTINE_REJECTED:
		o := outcome(now)
		o.ReviewedBy = "reviewer@example.com"
		o.Note = "Attachment not approved"
		return o
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_EXPIRED:
		// No reviewer and no note: nobody decided, which is the point.
		return outcome(now)
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED,
		panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_DELIVERED,
		panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING,
		panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED,
		panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID:
		return pushEvent(event, now)
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY:
		return pushusecases.ProviderHealthEvent{
			ProviderID: samplePushProvider, ProviderName: "Android app (FCM)", Channel: "PUSH",
			Health: "UNHEALTHY", Since: now.Unix(),
			Reason: "UNAUTHENTICATED: invalid_grant: Invalid JWT Signature.",
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED:
		return pushusecases.ProviderHealthEvent{
			ProviderID: samplePushProvider, ProviderName: "Android app (FCM)", Channel: "PUSH",
			Health: "HEALTHY", Since: now.Unix(),
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED:
		e := whatsAppEvent()
		e.Outcome, e.BroadcastID = "ACCEPTED", "6f1e2d3c-0000-4000-8000-00000000000a"
		return e
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_FAILED:
		e := whatsAppEvent()
		e.Outcome, e.ErrorMessage = "FAILED", "template is paused"
		return e
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS:
		e := whatsAppEvent()
		e.Outcome, e.Status, e.BroadcastID = "ACCEPTED", "READ", "6f1e2d3c-0000-4000-8000-00000000000a"
		e.WhatsAppMessageID = "wamid.HBgNNjI4MTIzNDU2Nzg5MBUCABEYEjQ1"
		return e
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_MESSAGE_RECEIVED:
		return whatsappusecases.InboundEvent{
			ProviderID: sampleWhatsAppProvider, ConversationID: sampleConversationID, MessageID: sampleInboundID,
			RoomID: "5a1b2c3d-0000-4000-8000-00000000000b", From: "6281234567890", Name: "Budi",
			Type: "text", Text: "Is my order ready?",
			ReplyBefore: now.Add(24 * time.Hour).Unix(), ReceivedAt: now.Unix(),
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_TEMPLATE_STATUS:
		return whatsappusecases.TemplateEvent{
			ProviderID: sampleWhatsAppProvider, TemplateID: "cf7a16bd-0000-4000-8000-00000000000c",
			Name: "order_shipped", Language: "id", Category: "UTILITY", Status: "APPROVED",
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_SENT:
		e := telegramEvent()
		e.Outcome, e.TelegramMessageID = "SENT", 4721
		return e
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_FAILED:
		e := telegramEvent()
		e.Outcome, e.Failure = "FAILED", "BLOCKED"
		e.ErrorMessage = "Blocked: the person blocked the bot. Forbidden: bot was blocked by the user"
		return e
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_MESSAGE_RECEIVED:
		return telegramusecases.InboundEvent{
			BotID: sampleTelegramBot, ConversationID: sampleConversationID, MessageID: sampleInboundID,
			ChatID: "123456789", ChatType: "private", ChatTitle: "Budi Santoso",
			FromID: 123456789, FromName: "Budi Santoso", FromUsername: "budi",
			Type: "text", Text: "Is my order ready?", TelegramMessageID: 4722, ReceivedAt: now.Unix(),
		}
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS:
		return telegramusecases.ChatStatusEvent{
			BotID: sampleTelegramBot, ConversationID: sampleConversationID, ChatID: "-1001234567890",
			ChatType: "supergroup", ChatTitle: "Order updates", OldStatus: "left", NewStatus: "member",
			ByID: 123456789, ByName: "Budi Santoso", ChangeAt: now.Unix(),
		}
	}
	return nil
}

func telegramEvent() telegramusecases.SendEvent {
	return telegramusecases.SendEvent{
		MessageID: sampleMessageID, DeliveryID: sampleEventID, BotID: sampleTelegramBot,
		ChatID: "123456789", ChatName: "Budi", Type: "text", Attempts: 1,
		Metadata: map[string]string{"order": "A-1042"},
	}
}

func whatsAppEvent() whatsappusecases.SendEvent {
	return whatsappusecases.SendEvent{
		MessageID: sampleMessageID, DeliveryID: sampleEventID, ProviderID: sampleWhatsAppProvider,
		Mode: "DIRECT", TemplateName: "order_shipped", ToNumber: "6281234567890", ToName: "Budi",
		Attempts: 1, Metadata: map[string]string{"order": "A-1042"},
	}
}

// sampleToken looks like an FCM registration token and is not one.
const sampleToken = "fSampleToken0:APA91bH-sample-sample-sample-sample-sample-sample-sample-sample-sample-sample-sample-sample-x7Qk2"

func pushEvent(event panmailv1.WebhookTriggerEvent, now time.Time) pushusecases.PushEvent {
	e := pushusecases.PushEvent{
		MessageID: sampleMessageID, DeliveryID: sampleEventID, ProviderID: samplePushProvider,
		RecipientID: "user-42", TargetKind: "TOKEN", Token: sampleToken,
		TargetDisplay: sampleToken[:8] + "…" + sampleToken[len(sampleToken)-6:],
		Platform:      "ANDROID", Attempts: 1,
		Metadata: map[string]string{"campaign": "order-shipped"},
	}
	switch event {
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED,
		panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_DELIVERED:
		e.Outcome = "ACCEPTED"
		e.FCMMessageID = "projects/example-app/messages/0:1700000000000000%31bd1c9631bd1c96"
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING:
		e.Outcome, e.ErrorCode, e.Blame = "RETRYING", "UNAVAILABLE", "fcm"
		e.ErrorMessage = "FCM is overloaded or briefly unavailable."
		e.NextAttemptAt = now.Add(30 * time.Second).Unix()
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_FAILED:
		e.Outcome, e.ErrorCode, e.Blame, e.Attempts = "FAILED", "UNAVAILABLE", "fcm", 6
		e.ErrorMessage = "FCM is overloaded or briefly unavailable."
	case panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID:
		e.Outcome, e.ErrorCode, e.Blame = "INVALID_TOKEN", "UNREGISTERED", "token"
		e.ErrorMessage = "Requested entity was not found."
	}
	return e
}

func emailEvent(tenantID string, now time.Time, t panmailv1.EmailEventType, metadata map[string]any, errorMessage string) *evententities.EmailEvent {
	return &evententities.EmailEvent{
		ID:           sampleEventID,
		TenantID:     tenantID,
		ProviderID:   sampleProvider,
		ProviderName: "Primary SMTP",
		MessageID:    sampleMessageID,
		Type:         t,
		Recipient:    "jane@example.org",
		Subject:      "Welcome to Example",
		Timestamp:    now,
		Metadata:     metadata,
		ErrorMessage: errorMessage,
	}
}

func outcome(now time.Time) emailfilter.OutcomeEvent {
	return emailfilter.OutcomeEvent{
		ID:         sampleReviewID,
		Direction:  string(emailfilter.DirectionOutbound),
		MessageID:  sampleMessageID,
		RuleID:     sampleRuleID,
		RuleName:   "Hold large attachments",
		From:       "billing@example.com",
		Recipients: []string{"jane@example.org"},
		Subject:    "Your invoice for October",
		HeldAt:     now.Add(-2 * time.Hour),
		DecidedAt:  now,
	}
}
