// Package usecases connects Qontak numbers, sends WhatsApp templates one by
// one or as Qontak broadcasts, runs the send queue, takes Qontak's webhooks
// and answers the WhatsApp API.
package usecases

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	qontak "github.com/gsoultan/qontak-sdk"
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
		"whatsapp: set this gateway's public URL in the system settings first; Qontak needs an https address to call")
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

// QontakError is Qontak refusing a call the API made on the caller's
// behalf, such as a template submission or a reply.
type QontakError struct{ Err error }

func (e *QontakError) Error() string { return "Qontak: " + qontakText(e.Err) }
func (e *QontakError) Unwrap() error { return e.Err }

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

// qontakText is what Qontak said, without the client's prefixes.
func qontakText(err error) string {
	var api *qontak.APIError
	if errors.As(err, &api) {
		if api.Message != "" {
			return clip(api.Message)
		}
		return fmt.Sprintf("HTTP %d", api.StatusCode)
	}
	return clip(err.Error())
}

// unknownOutcome explains a send whose answer never came.
const unknownOutcome = "Qontak's answer never arrived, so the message may or may not have gone. " +
	"Panmail does not send it again on its own, which could deliver it twice; check in Qontak before retrying"

// verdict is what a call to Qontak came to.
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

// classify reads a Qontak call's error. Only a call that provably did not
// reach Qontak, or that Qontak refused with a status saying so, is retried:
// a send repeated after an unclear failure can deliver a message twice.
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

// isValidation reports a request the qontak client refused to build. Those
// read "qontak: <reason>" and wrap nothing.
func isValidation(err error) bool {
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

// withTimeout bounds one call to Qontak made for an API request.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}
