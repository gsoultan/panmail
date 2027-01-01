// Package responses keeps what a provider answered to a send, on every
// channel, so a send's details can show it: the answer to the call itself,
// and what the provider later said became of the message.
//
// Saving is best effort. It never fails, delays or repeats a send.
package responses

import (
	"context"
	"strings"
	"time"

	"github.com/gsoultan/gsmail"
)

// Kind is which answer a response is.
type Kind int16

const (
	// KindSend is the provider's answer to the send.
	KindSend Kind = 1
	// KindDelivery is what the provider later said became of the message.
	KindDelivery Kind = 2
)

// Channel is the channel a send went through.
type Channel int16

const (
	ChannelEmail    Channel = 1
	ChannelWhatsApp Channel = 2
	ChannelTelegram Channel = 3
	ChannelPush     Channel = 4
)

// Response is the last thing a provider said about one send.
type Response struct {
	TenantID string
	// MessageID is the send. A delivery result of an email leaves it empty
	// and gives ExternalID, which finds the send it belongs to.
	MessageID string
	// Subject is the part of the send: a delivery's id, an email recipient,
	// or "" for a whole WhatsApp broadcast.
	Subject string
	Kind    Kind
	Channel Channel
	// Source is who answered: "Qontak", "FCM", "SendGrid".
	Source string
	// Via is how the answer came when it was not the answer to a call:
	// "webhook" or "broadcast log".
	Via        string
	HTTPStatus int
	// Body is JSON as the provider sent it, or plain text from one that
	// answers in text, such as an SMTP server.
	Body string
	// ExternalID is the provider's own id for an email.
	ExternalID string
	At         time.Time
}

// Saver keeps responses. A nil *Recorder is a Saver that keeps nothing.
type Saver interface {
	Save(ctx context.Context, r Response)
}

// Reader gives a send's responses.
type Reader interface {
	List(ctx context.Context, tenantID, messageID string) ([]Response, error)
}

// ExternalKey is the part of a provider's message id that the answer to the
// send and the provider's webhooks have in common: Mailgun puts one of them in
// angle brackets, and SendGrid's webhooks add the server that took it.
func ExternalKey(id string) string {
	id = strings.Trim(strings.TrimSpace(id), "<>")
	for _, cut := range []string{".filter", ".recv"} {
		if i := strings.Index(id, cut); i > 0 {
			id = id[:i]
		}
	}
	return id
}

// EmailSubject is an email recipient as a Subject: the bare address in lower
// case, however the send or a webhook spelled it.
func EmailSubject(address string) string { return gsmail.NormalizeAddress(address) }
