// Package usecases connects WhatsApp numbers through Qontak, Meta's Cloud
// API or Twilio, sends templates one by one or as Qontak broadcasts, runs
// the send queue, takes the providers' webhooks and answers the WhatsApp
// API.
package usecases

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/whatsapp/channels"
)

// Errors the API turns into a status. InvalidError carries the reason a
// request was refused.
var (
	ErrProviderNotFound      = errors.New("whatsapp: no WhatsApp provider with that id")
	ErrMessageNotFound       = errors.New("whatsapp: no WhatsApp send with that id")
	ErrTemplateNotFound      = errors.New("whatsapp: no template with that id; sync the provider's templates first")
	ErrConversationNotFound  = errors.New("whatsapp: no conversation with that id")
	ErrEncryptionUnavailable = errors.New(
		"whatsapp: a client secret needs a data encryption key, and this gateway has none")
	ErrIdempotencyConflict = errors.New(
		"whatsapp: this idempotency_key was already used for a different send")
	// ErrWindowClosed is a free reply after WhatsApp's 24-hour window.
	ErrWindowClosed = errors.New(
		"whatsapp: the customer last wrote more than 24 hours ago; only an approved template can be sent now")
	// ErrNoPublicURL is a webhook connection without a public address.
	ErrNoPublicURL = errors.New(
		"whatsapp: set this gateway's public URL in the system settings first; the provider needs an https address to call")
	// ErrWebhookRefused is a webhook call whose provider or secret is wrong.
	ErrWebhookRefused = errors.New("whatsapp: unknown webhook")
)

// InvalidError is a request refused for what it asks.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

func invalid(format string, args ...any) error {
	return &InvalidError{Err: fmt.Errorf(format, args...)}
}

// ProviderError is the provider's API refusing a call Panmail made on the
// caller's behalf, such as a template submission or a reply. API names it:
// Qontak, Meta or Twilio.
type ProviderError struct {
	API string
	Err error
}

func (e *ProviderError) Error() string {
	api := e.API
	if api == "" {
		api = "Qontak"
	}
	return api + ": " + qontakText(e.Err)
}
func (e *ProviderError) Unwrap() error { return e.Err }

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

// qontakText is what the provider said, without the client's prefixes.
func qontakText(err error) string {
	var api *qontak.APIError
	if errors.As(err, &api) {
		if api.Message != "" {
			return clip(api.Message)
		}
		return fmt.Sprintf("HTTP %d", api.StatusCode)
	}
	var ce *channels.APIError
	if errors.As(err, &ce) {
		if n, err := strconv.Atoi(ce.Code); err == nil && n != 0 {
			return clip(channels.FailureReason(n, ce.Message))
		}
		msg := ce.Message
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", ce.StatusCode)
		}
		if ce.Code != "" {
			msg += " (code " + ce.Code + ")"
		}
		return clip(msg)
	}
	return clip(err.Error())
}

// unknownOutcome explains a send whose answer never came.
const unknownOutcome = "The provider's answer never arrived, so the message may or may not have gone. " +
	"Panmail does not send it again on its own, which could deliver it twice; check with the provider before retrying"

// verdict is what a call to a provider's API came to.
type verdict struct {
	// retry: the call did not happen or Qontak asked to try later.
	retry bool
	// unknown: the call may have taken effect.
	unknown bool
	// credential: Qontak refused the credentials.
	credential bool
	retryAfter time.Duration
	httpStatus int
	text       string
}

func (v verdict) ok() bool { return !v.retry && !v.unknown && v.text == "" && v.httpStatus == 0 }

// classify reads a provider call's error. Only a call that provably did not
// reach the API, or that the API refused with a status saying so, is
// retried: a send repeated after an unclear failure can deliver a message
// twice.
func classify(err error) verdict {
	if err == nil {
		return verdict{}
	}
	var api *qontak.APIError
	if errors.As(err, &api) {
		v := verdict{httpStatus: api.StatusCode, text: qontakText(err), retryAfter: api.RetryAfter}
		switch {
		case api.Unauthorized():
			v.retry, v.credential = true, true
		case api.StatusCode == 429 || api.StatusCode == 408 || api.StatusCode == 503:
			// Refused before any work: too many requests, or not now.
			v.retry = true
		case api.StatusCode >= 500:
			v.unknown = true
		}
		return v
	}
	var ce *channels.APIError
	if errors.As(err, &ce) {
		v := verdict{httpStatus: ce.StatusCode, text: qontakText(err), retryAfter: ce.RetryAfter}
		switch {
		case ce.Credential:
			v.retry, v.credential = true, true
		case ce.RateLimited || ce.StatusCode == 429 || ce.StatusCode == 408 || ce.StatusCode == 503:
			v.retry = true
		case ce.StatusCode >= 500:
			v.unknown = true
		}
		if v.httpStatus == 0 {
			v.httpStatus = 400
		}
		return v
	}
	if notSent(err) {
		return verdict{retry: true, text: clip(err.Error())}
	}
	if isValidation(err) {
		// A request the client refused to build: nothing was sent.
		return verdict{text: clip(err.Error())}
	}
	return verdict{unknown: true, text: unknownOutcome + " (" + clip(err.Error()) + ")"}
}

// notSent reports whether a transport error happened before the request
// could reach Qontak: a failed lookup or connection.
func notSent(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// isValidation reports a request the client refused to build: the channels
// package's ValidationError, or the qontak client's errors, which read
// "qontak: <reason>" and wrap nothing.
func isValidation(err error) bool {
	var ve *channels.ValidationError
	if errors.As(err, &ve) {
		return true
	}
	var api *qontak.APIError
	if err == nil || errors.As(err, &api) || errors.Unwrap(err) != nil {
		return false
	}
	msg := err.Error()
	return strings.HasPrefix(msg, "qontak: ") && !strings.Contains(msg, "response")
}

// Digits keeps the digits of a phone number: "+62 812-3456" is
// "628123456". Qontak and WhatsApp spell numbers that way.
func Digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// normaliseNumber checks a number in international form.
func normaliseNumber(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, r := range s {
		if !(r >= '0' && r <= '9') && !strings.ContainsRune("+ -().", r) {
			return "", invalid("%q is not a phone number", s)
		}
	}
	d := Digits(s)
	if len(d) < 8 || len(d) > 15 || d[0] == '0' {
		return "", invalid("%q must be a number in international form, such as 6281234567890", s)
	}
	return d, nil
}

// withTimeout bounds one call to a provider made for an API request.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}
