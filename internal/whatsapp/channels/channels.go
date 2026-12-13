// Package channels speaks to the WhatsApp Business APIs a provider can go
// through: Qontak (Mekari), Meta's own Cloud API, and Twilio. Each is a
// Driver; the WhatsApp usecases hold only the interface and never learn which
// API answered.
//
// What differs between them, and is decided here rather than above:
//
//   - Qontak takes a template by its id, Meta by its name and language, and
//     Twilio by its Content SID. The usecase passes all three and each driver
//     uses what it needs.
//   - Only Qontak sends a broadcast to a contact list in one call. The other
//     two send each number on its own, which the queue already does.
//   - Webhooks: Qontak signs nothing (the URL carries a secret), Meta signs
//     with its app secret, Twilio with the account's auth token.
package channels

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Number is a WhatsApp number an account can send from.
type Number struct {
	// SenderID is how the API names the number: Qontak's channel
	// integration, Meta's phone number id, or the number itself for Twilio.
	SenderID    string
	PhoneNumber string
	AccountName string
	// Cloud is a Qontak number on the WhatsApp Cloud API. Meta's numbers are
	// all on it; Twilio's question does not arise.
	Cloud bool
}

// KeyValue is one header parameter: "url" and "filename" for media, "text"
// for a text header.
type KeyValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Header is a template header's parameters.
type Header struct {
	// Format is IMAGE, VIDEO, DOCUMENT or TEXT.
	Format string     `json:"format"`
	Params []KeyValue `json:"params"`
}

// Value returns the header parameter key, or "".
func (h *Header) Value(key string) string {
	for _, p := range h.Params {
		if p.Key == key {
			return p.Value
		}
	}
	return ""
}

// Button is a dynamic button's value: the end of a URL button's link, or a
// quick reply's payload.
type Button struct {
	Index string `json:"index"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// TemplateSend is one approved template to one number.
type TemplateSend struct {
	ToNumber string
	ToName   string
	// TemplateID is the API's id for the template (Twilio's Content SID);
	// TemplateName and Language are what Meta sends by.
	TemplateID   string
	TemplateName string
	Language     string
	// Values fill {{1}}, {{2}}… in order.
	Values  []string
	Header  *Header
	Buttons []Button
	// StatusURL is where the API should report what became of the message,
	// for an API that takes it per message (Twilio). Empty sends none.
	StatusURL string
}

// Sent is an API taking a message.
type Sent struct {
	// ID is the API's id for it: Qontak's broadcast, Meta's wamid, Twilio's
	// message SID. Status webhooks name it.
	ID string
	// URL is the media's address as the API keeps it, when it says.
	URL string
}

// Template is a template as the API lists it.
type Template struct {
	ID        string
	Name      string
	Language  string
	Category  string
	Status    string // upper case: APPROVED, PENDING, REJECTED…
	Body      string
	Header    string // JSON, as the API gave it
	Footer    string
	Buttons   string // JSON, as the API gave it
	Variables int
}

// NewTemplate is a template to submit for review.
type NewTemplate struct {
	Name         string
	Category     string
	Language     string
	Body         string
	BodyExamples []string
	HeaderText   string
	Footer       string
}

// Message types a free reply can be.
const (
	TypeText     = "text"
	TypeImage    = "image"
	TypeDocument = "document"
	TypeAudio    = "audio"
	TypeVideo    = "video"
)

// Reply is a free message inside the customer's 24-hour window.
type Reply struct {
	// ToNumber is the customer's number; RoomID and Cloud are Qontak's
	// address for the same conversation.
	ToNumber string
	RoomID   string
	Cloud    bool
	Type     string
	Text     string
	MediaURL string
	// LocalID is Panmail's id for the message, for an API that echoes one.
	LocalID   string
	StatusURL string
}

// MediaHost is an API that sends media only from its own storage: Qontak,
// whose file uploader puts a file in its S3 bucket and answers with the URL
// a send then names. Meta and Twilio fetch a public link themselves.
type MediaHost interface {
	// HostMedia stores a file and returns the URL to send it by.
	HostMedia(ctx context.Context, fileName string, r io.Reader) (string, error)
}

// Driver is one account on one WhatsApp Business API.
type Driver interface {
	// Numbers lists the numbers the account can send from. An API with no
	// way to list them answers ErrCannotList.
	Numbers(ctx context.Context) ([]Number, error)
	// LookUp checks the credentials and the number, and says what the API
	// knows of it.
	LookUp(ctx context.Context, senderID string) (Number, error)
	SendTemplate(ctx context.Context, senderID string, s TemplateSend) (Sent, error)
	Reply(ctx context.Context, senderID string, r Reply) (Sent, error)
	Templates(ctx context.Context) ([]Template, error)
	CreateTemplate(ctx context.Context, t NewTemplate) error
}

// ErrCannotList is an API that does not list its numbers: the number is
// typed in.
var ErrCannotList = errors.New("this API does not list its numbers; type the number to send from")

// APIError is an API refusing a call, in the same shape whichever API it
// was. The qontak package's own error is read alongside it.
type APIError struct {
	API        string
	StatusCode int
	// Code is the API's own error code, when it gives one.
	Code    string
	Message string
	// Credential is the API saying the credentials are wrong or expired.
	Credential bool
	// RateLimited is the API saying to slow down.
	RateLimited bool
	RetryAfter  time.Duration
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s (code %s, HTTP %d)", e.API, msg, e.Code, e.StatusCode)
	}
	return fmt.Sprintf("%s: %s (HTTP %d)", e.API, msg, e.StatusCode)
}

// ValidationError is a request a driver refused to build: nothing was sent.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func refuse(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// retryAfter reads a Retry-After header given in seconds.
func retryAfter(h http.Header) time.Duration {
	var n int
	if _, err := fmt.Sscanf(h.Get("Retry-After"), "%d", &n); err == nil && n > 0 && n < 3600 {
		return time.Duration(n) * time.Second
	}
	return 0
}
