// Package entities holds the WhatsApp feature's types: providers (a
// WhatsApp Business API account, through Qontak, Meta's Cloud API or Twilio,
// and a number), templates, sends, deliveries, and the inbox's
// conversations and messages.
//
// The numeric values of Outcome, Status, Mode, BulkState and Direction are
// the protobuf enum numbers and what the database stores.
package entities

import "time"

// Outcome is Panmail's side of a delivery: did Qontak take it. Values match
// panmailv1.WhatsAppOutcome.
type Outcome int16

const (
	OutcomeUnspecified Outcome = 0
	OutcomeQueued      Outcome = 1
	OutcomeAccepted    Outcome = 2
	OutcomeRetrying    Outcome = 3
	OutcomeFailed      Outcome = 4
)

// Final reports whether nothing more will happen to the delivery on its own.
func (o Outcome) Final() bool { return o == OutcomeAccepted || o == OutcomeFailed }

// Status is WhatsApp's side of a message, as Qontak's webhooks report it.
// Values match panmailv1.WhatsAppStatus.
type Status int16

const (
	StatusNone      Status = 0
	StatusPending   Status = 1
	StatusSent      Status = 2
	StatusDelivered Status = 3
	StatusRead      Status = 4
	StatusFailed    Status = 5
)

// ParseStatus reads Qontak's status words. Unknown words give StatusNone.
func ParseStatus(s string) Status {
	switch s {
	case "pending", "created", "queued":
		return StatusPending
	case "sent":
		return StatusSent
	case "delivered":
		return StatusDelivered
	case "read":
		return StatusRead
	case "failed", "failure", "error":
		return StatusFailed
	}
	return StatusNone
}

// Advance returns the status after next arrives. Webhooks can come out of
// order, so a status never goes back (a "sent" after "read" is ignored);
// a failure always wins.
func (s Status) Advance(next Status) Status {
	if next == StatusFailed {
		return StatusFailed
	}
	if s == StatusFailed || next <= s {
		return s
	}
	return next
}

// Mode is how a send reaches Qontak. Values match panmailv1.WhatsAppSendMode.
type Mode int16

const (
	// ModeDirect queues one direct template send per recipient: each has
	// its own values, status and retries.
	ModeDirect Mode = 1
	// ModeBulk uploads the recipients as a Qontak contact list and makes one
	// Qontak broadcast.
	ModeBulk Mode = 2
)

// BulkState is where a bulk send stands. Values match
// panmailv1.WhatsAppBulkState.
type BulkState int16

const (
	BulkNone      BulkState = 0
	BulkUpload    BulkState = 1
	BulkImporting BulkState = 2
	BulkSent      BulkState = 3
	BulkFailed    BulkState = 4
)

// Active reports whether the worker still has something to do.
func (b BulkState) Active() bool { return b == BulkUpload || b == BulkImporting }

// Direction says which way a chat message went. Values match
// panmailv1.WhatsAppDirection.
type Direction int16

const (
	DirectionInbound  Direction = 1
	DirectionOutbound Direction = 2
)

// Health is a provider's state. Values match panmailv1.WhatsAppProviderHealth.
type Health int16

const (
	HealthHealthy   Health = 1
	HealthUnhealthy Health = 2
)

// Kind is which WhatsApp Business API a provider goes through. Values match
// panmailv1.WhatsAppProviderKind; 0 is read as Qontak, which every provider
// was before there was a choice.
type Kind int16

const (
	KindQontak Kind = 1
	KindMeta   Kind = 2
	KindTwilio Kind = 3
)

// Valid reports whether k names a known API.
func (k Kind) Valid() bool { return k == KindQontak || k == KindMeta || k == KindTwilio }

// Or0 reads the unset kind as Qontak.
func (k Kind) Or0() Kind {
	if k == 0 {
		return KindQontak
	}
	return k
}

// Label is the API's name, for messages people read.
func (k Kind) Label() string {
	switch k.Or0() {
	case KindMeta:
		return "Meta"
	case KindTwilio:
		return "Twilio"
	}
	return "Qontak"
}

// DefaultRateLimitPerMinute is Qontak's documented limit for direct sends,
// and a conservative start for the other APIs.
const DefaultRateLimitPerMinute = 100

// SessionWindow is how long after a customer's message free replies are
// allowed.
const SessionWindow = 24 * time.Hour

// Provider is one set of Mekari credentials and the number it sends from.
//
// What the generic fields hold depends on Kind:
//
//	field                 Qontak                  Meta Cloud API          Twilio
//	ClientID              Mekari HMAC client id   WhatsApp Business       Account SID
//	                                              Account (WABA) id
//	ClientSecret          Mekari client secret    access token            auth token
//	SigningSecret         (none)                  app secret              (none: the auth token signs)
//	BaseURL               Mekari gateway          (none)                  (none)
//	ChannelIntegrationID  channel integration     phone number id         sender number, digits
type Provider struct {
	ID       string
	TenantID string
	Name     string
	Kind     Kind

	ClientID string
	// ClientSecret is decrypted; empty on a provider read for display.
	ClientSecret string
	// SigningSecret checks the API's webhook signatures (Meta's app
	// secret). Decrypted like ClientSecret, and stored sealed with it.
	SigningSecret string
	// BaseURL is empty for Mekari's gateway.
	BaseURL string

	ChannelIntegrationID string
	PhoneNumber          string
	AccountName          string
	Cloud                bool

	RateLimitPerMinute int

	WebhookSecretHash  string
	WebhookBaseURL     string
	WebhookConnectedAt time.Time

	Health      Health
	HealthSince time.Time
	HealthNote  string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Rate is the direct sends a minute the provider allows.
func (p *Provider) Rate() int {
	if p.RateLimitPerMinute > 0 {
		return p.RateLimitPerMinute
	}
	return DefaultRateLimitPerMinute
}

// Template is a provider's message template, copied from Qontak.
type Template struct {
	ProviderID string
	ID         string
	TenantID   string
	Name       string
	Language   string
	Category   string
	Status     string
	Body       string
	Header     string
	Footer     string
	Buttons    string
	Variables  int
	UpdatedAt  time.Time
}

// Approved reports whether the template can be sent.
func (t *Template) Approved() bool { return t.Status == "APPROVED" }

// Message is one send of one template.
type Message struct {
	ID             string
	TenantID       string
	ProviderID     string
	IdempotencyKey string
	RequestHash    string
	Name           string
	Mode           Mode
	TemplateID     string
	TemplateName   string
	Language       string
	Recipients     int

	BroadcastID   string
	ContactListID string
	BulkState     BulkState
	BulkError     string
	// BulkParams is the broadcast's parameters, JSON.
	BulkParams  string
	SendAt      time.Time
	NextCheckAt time.Time
	ClaimToken  string

	Metadata  map[string]string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// HTTPInFlight is a delivery's HTTP status while a worker is sending it.
// No answer has this status, so a delivery claimed with it was cut off by
// a crash, and whether it reached the provider is unknown.
const HTTPInFlight = -1

// Delivery is the message to one number.
type Delivery struct {
	ID         string
	TenantID   string
	MessageID  string
	ProviderID string
	ToNumber   string
	ToName     string
	// Params are the body values, by position ("1" for {{1}}). Empty once
	// the delivery is final.
	Params map[string]string

	Outcome       Outcome
	Status        Status
	StatusAt      time.Time
	Attempts      int
	NextAttemptAt time.Time
	ClaimToken    string

	BroadcastID string
	WaMessageID string
	HTTPStatus  int
	ErrorText   string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Filter narrows a delivery list.
type Filter struct {
	ProviderID string
	MessageID  string
	Outcomes   []Outcome
	Statuses   []Status
	// Number matches the start of the number.
	Number string
	From   time.Time
	To     time.Time
	Limit  int
	// Before pages: deliveries created before this one.
	BeforeID        string
	BeforeCreatedAt time.Time
}

// Counts is a report's totals.
type Counts struct {
	Total     int64
	Queued    int64
	Retrying  int64
	Accepted  int64
	Failed    int64
	Sent      int64
	Delivered int64
	Read      int64
	WaFailed  int64
}

// Conversation is one customer's thread: a Qontak room.
type Conversation struct {
	ID             string
	TenantID       string
	ProviderID     string
	RoomID         string
	CustomerNumber string
	CustomerName   string
	Cloud          bool
	LastInboundAt  time.Time
	LastMessageAt  time.Time
	LastPreview    string
	Unread         int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// WindowOpen reports whether free text and media may be sent at now.
func (c *Conversation) WindowOpen(now time.Time) bool {
	return !c.LastInboundAt.IsZero() && now.Sub(c.LastInboundAt) < SessionWindow
}

// WindowClosesAt is when the reply window closes, zero if it never opened.
func (c *Conversation) WindowClosesAt() time.Time {
	if c.LastInboundAt.IsZero() {
		return time.Time{}
	}
	return c.LastInboundAt.Add(SessionWindow)
}

// ChatMessage is one message of a conversation.
type ChatMessage struct {
	ID             string
	TenantID       string
	ConversationID string
	QontakID       string
	Direction      Direction
	SenderName     string
	Type           string
	Text           string
	MediaURL       string
	Status         Status
	ErrorText      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Preview is a short line for the conversation list.
func (m *ChatMessage) Preview() string {
	s := m.Text
	if s == "" {
		s = "[" + m.Type + "]"
	}
	r := []rune(s)
	if len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return s
}
