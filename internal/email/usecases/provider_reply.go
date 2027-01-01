package usecases

import (
	"context"
	"time"

	"github.com/gsoultan/gsmail"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
)

// takesEnvelope reports whether a provider can be told who gets a copy apart
// from who its headers name. Only SMTP can; the HTTP APIs have no envelope.
func takesEnvelope(t panmailv1.ProviderType) bool {
	return t == panmailv1.ProviderType_PROVIDER_TYPE_SMTP
}

func replySource(t panmailv1.ProviderType) string {
	switch t {
	case panmailv1.ProviderType_PROVIDER_TYPE_SENDGRID:
		return "SendGrid"
	case panmailv1.ProviderType_PROVIDER_TYPE_SES:
		return "SES"
	case panmailv1.ProviderType_PROVIDER_TYPE_POSTMARK:
		return "Postmark"
	case panmailv1.ProviderType_PROVIDER_TYPE_MAILGUN:
		return "Mailgun"
	}
	return "SMTP"
}

// sendKeepingReply sends one recipient's copy and keeps what the mail
// provider answered about it, accepted or refused.
func (u *sendEmailUsecase) sendKeepingReply(
	ctx context.Context, sender gsmail.Sender, msg gsmail.Email,
	tenantID, messageID, recipient string, t panmailv1.ProviderType,
) error {
	if u.responses == nil {
		return sender.Send(ctx, msg)
	}
	var r gsmail.Reply
	err := sender.Send(gsmail.WithReply(ctx, &r), msg)
	if r.StatusCode != 0 || r.Body != "" {
		u.responses.Save(ctx, responses.Response{
			TenantID: tenantID, MessageID: messageID, Subject: responses.EmailSubject(recipient),
			Kind: responses.KindSend, Channel: responses.ChannelEmail, Source: replySource(t),
			HTTPStatus: r.StatusCode, Body: r.Body, ExternalID: r.MessageID, At: time.Now().UTC(),
		})
	}
	return err
}
