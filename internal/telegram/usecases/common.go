// Package usecases connects Telegram bots, sends messages to chats through a
// paced queue, takes the bots' webhooks into an inbox and answers the
// Telegram API.
package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
)

// Errors the API turns into a status. InvalidError carries the reason a
// request was refused.
var (
	ErrBotNotFound           = errors.New("telegram: no Telegram bot with that id")
	ErrMessageNotFound       = errors.New("telegram: no Telegram send with that id")
	ErrMediaNotFound         = errors.New("telegram: no uploaded file with that media_id; upload it again (files are kept 7 days)")
	ErrConversationNotFound  = errors.New("telegram: no conversation with that id")
	ErrChatMessageNotFound   = errors.New("telegram: no chat message with that id")
	ErrNoFile                = errors.New("telegram: this message carries no file")
	ErrEncryptionUnavailable = errors.New(
		"telegram: a bot token needs a data encryption key, and this gateway has none")
	ErrIdempotencyConflict = errors.New(
		"telegram: this idempotency_key was already used for a different send")
	// ErrNoPublicURL is a webhook connection without a public address.
	ErrNoPublicURL = errors.New(
		"telegram: set this gateway's public https URL in the system settings first; Telegram calls only https addresses on port 443, 80, 88 or 8443")
	// ErrWebhookRefused is a webhook call whose bot or secret is wrong.
	ErrWebhookRefused = errors.New("telegram: unknown webhook")
	// ErrChatBlocked is a reply into a chat the bot can no longer write to.
	ErrChatBlocked = errors.New("telegram: the bot can no longer write to this chat: the person blocked it, or it left the group")
)

// InvalidError is a request refused for what it asks.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

func invalid(format string, args ...any) error {
	return &InvalidError{Err: fmt.Errorf(format, args...)}
}

// TelegramError is Telegram refusing a call Panmail made on the caller's
// behalf, such as a reply or a webhook change.
type TelegramError struct{ Err error }

func (e *TelegramError) Error() string { return "Telegram: " + apiText(e.Err) }
func (e *TelegramError) Unwrap() error { return e.Err }

// maxErrorText bounds an explanation kept on a delivery.
const maxErrorText = 300

// clip bounds s to maxErrorText bytes on a rune boundary.
func clip(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= maxErrorText {
		return s
	}
	s = s[:maxErrorText]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// apiText is what Telegram said, without the client's prefix.
func apiText(err error) string {
	var api *botapi.APIError
	if errors.As(err, &api) {
		if api.Description != "" {
			return clip(api.Description)
		}
		return fmt.Sprintf("HTTP %d", api.StatusCode)
	}
	return clip(strings.TrimPrefix(err.Error(), "telegram: "))
}

// unknownOutcome explains a send whose answer never came.
const unknownOutcome = "Telegram's answer never arrived, so the message may or may not be in the chat. " +
	"Panmail does not send it again on its own, which could post it twice; check the chat before retrying"

// verdict is what a call to Telegram came to.
type verdict struct {
	// retry: the call did not happen, or Telegram asked to try later.
	retry bool
	// unknown: the call may have taken effect.
	unknown bool
	// credential: Telegram refused the token.
	credential bool
	failure    entities.Failure
	retryAfter time.Duration
	// migrateTo is a group's supergroup id: send there instead.
	migrateTo  int64
	httpStatus int
	text       string
}

// classify reads a call's error. Only a call that provably did not reach
// Telegram, or that Telegram refused with a status saying so, is retried: a
// send repeated after an unclear failure can post a message twice.
func classify(err error) verdict {
	if err == nil {
		return verdict{}
	}
	var api *botapi.APIError
	if errors.As(err, &api) {
		v := verdict{httpStatus: api.StatusCode, text: apiText(err), retryAfter: api.RetryAfter}
		desc := strings.ToLower(api.Description)
		switch {
		case api.MigrateToChatID != 0:
			v.retry, v.migrateTo = true, api.MigrateToChatID
			v.text = "the group became a supergroup; sending to its new id"
		case api.Unauthorized():
			v.retry, v.credential, v.failure = true, true, entities.FailureUnauthorized
		case api.Code == 429 || api.StatusCode == 429:
			v.retry = true
		case api.Code == 403 || api.StatusCode == 403:
			switch {
			case strings.Contains(desc, "blocked"):
				v.failure = entities.FailureBlocked
				v.text = "Blocked: the person blocked the bot. " + v.text
			case strings.Contains(desc, "deactivated"):
				v.failure = entities.FailureDeactivated
			default:
				v.failure = entities.FailureNotAMember
			}
		case api.Code == 400 || api.StatusCode == 400:
			if strings.Contains(desc, "chat not found") || strings.Contains(desc, "peer_id_invalid") ||
				strings.Contains(desc, "user not found") {
				v.failure = entities.FailureChatNotFound
				v.text = "Chat not found: the person has not started the bot, or the id is wrong. " + v.text
			} else {
				v.failure = entities.FailureBadRequest
			}
		case api.StatusCode >= 500:
			v.unknown, v.failure = true, entities.FailureUnknown
			v.text = unknownOutcome + " (" + v.text + ")"
		default:
			v.failure = entities.FailureBadRequest
		}
		return v
	}
	var te *botapi.TransportError
	if errors.As(err, &te) && te.Dial {
		return verdict{retry: true, text: clip(err.Error())}
	}
	var ve *botapi.ValidationError
	if errors.As(err, &ve) {
		return verdict{failure: entities.FailureBadRequest, text: clip(ve.Reason)}
	}
	return verdict{unknown: true, failure: entities.FailureUnknown, text: unknownOutcome + " (" + clip(err.Error()) + ")"}
}

// withTimeout bounds one call to Telegram made for an API request.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}
