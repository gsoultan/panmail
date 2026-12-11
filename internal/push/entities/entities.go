// Package entities holds the push feature's types: providers, messages,
// deliveries and the codes that say what became of each.
//
// The numeric values of Outcome, TargetKind and Platform are the protobuf
// enum numbers, and they are also what the database stores, so a value can
// cross from a row to the wire without a lookup table. ErrorCode is the
// gateway's own, and is never sent as a number.
package entities

import (
	"crypto/sha256"
	"time"
)

// Outcome is what became of one delivery. Values match panmailv1.PushOutcome.
type Outcome int16

const (
	OutcomeUnspecified   Outcome = 0
	OutcomeQueued        Outcome = 1
	OutcomeAccepted      Outcome = 2
	OutcomeRetrying      Outcome = 3
	OutcomeInvalidToken  Outcome = 4
	OutcomeRejected      Outcome = 5
	OutcomeFailed        Outcome = 6
	OutcomeProviderError Outcome = 7

	// NumOutcomes bounds the counters' first dimension.
	NumOutcomes = 8
)

// Final reports whether nothing more will happen to a delivery on its own.
func (o Outcome) Final() bool {
	switch o {
	case OutcomeAccepted, OutcomeInvalidToken, OutcomeRejected, OutcomeFailed, OutcomeProviderError:
		return true
	}
	return false
}

// Retryable reports whether a person may queue a final delivery again: one
// that failed for a reason that can pass. A dead token, a refused payload and
// an accepted message are not.
func (o Outcome) Retryable() bool {
	return o == OutcomeFailed || o == OutcomeProviderError
}

// KeepsTarget reports whether a delivery in this state still needs its whole
// target. Everything else forgets it, so a token is stored only as long as
// it can still be used.
func (o Outcome) KeepsTarget() bool {
	return o == OutcomeQueued || o == OutcomeRetrying || o.Retryable()
}

// TargetKind says what a delivery is addressed to. Values match
// panmailv1.PushTargetKind.
type TargetKind int16

const (
	TargetToken     TargetKind = 1
	TargetTopic     TargetKind = 2
	TargetCondition TargetKind = 3
)

// FieldName is the FCM message field the target goes in.
func (k TargetKind) FieldName() string {
	switch k {
	case TargetTopic:
		return "topic"
	case TargetCondition:
		return "condition"
	}
	return "token"
}

// Platform is optional caller-supplied context for the report. Values match
// panmailv1.PushPlatform.
type Platform int16

const (
	PlatformUnknown Platform = 0
	PlatformAndroid Platform = 1
	PlatformIOS     Platform = 2
	PlatformWeb     Platform = 3

	NumPlatforms = 4
)

// Health is a provider's state. Values match panmailv1.PushProviderHealth.
type Health int16

const (
	HealthHealthy   Health = 1
	HealthUnhealthy Health = 2
)

// Provider is one Firebase project reached with one service account.
type Provider struct {
	ID       string
	TenantID string
	Name     string

	// ServiceAccountJSON is the decrypted credential. Empty on a provider
	// read for display.
	ServiceAccountJSON string

	ProjectID   string
	ClientEmail string
	KeyID       string

	AndroidPriority        string
	TTLSeconds             int
	RateLimitPerSecond     int
	UnhealthyAfterErrors   int
	UnhealthyWindowSeconds int

	Health      Health
	HealthSince time.Time
	HealthNote  string

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Defaults applied when a provider leaves a setting at zero.
const (
	DefaultRateLimitPerSecond     = 500
	DefaultUnhealthyAfterErrors   = 3
	DefaultUnhealthyWindowSeconds = 300
)

// RateLimit is the provider's send rate with its default.
func (p *Provider) RateLimit() int {
	if p.RateLimitPerSecond > 0 {
		return p.RateLimitPerSecond
	}
	return DefaultRateLimitPerSecond
}

// UnhealthyThreshold is how many credential errors within the window mark
// the provider unhealthy, with defaults.
func (p *Provider) UnhealthyThreshold() (int, time.Duration) {
	n, w := p.UnhealthyAfterErrors, p.UnhealthyWindowSeconds
	if n <= 0 {
		n = DefaultUnhealthyAfterErrors
	}
	if w <= 0 {
		w = DefaultUnhealthyWindowSeconds
	}
	return n, time.Duration(w) * time.Second
}

// Message is one send: the FCM message without its target.
type Message struct {
	ID             string
	TenantID       string
	ProviderID     string
	IdempotencyKey string
	RequestHash    string
	RecipientID    string
	TargetKind     TargetKind
	// Payload is the FCM message object as JSON, with no target field.
	Payload   []byte
	Metadata  map[string]string
	CreatedAt time.Time
}

// Delivery is one message to one target.
type Delivery struct {
	ID          string
	TenantID    string
	MessageID   string
	ProviderID  string
	RecipientID string

	TargetKind TargetKind
	// Target is the whole token, topic or condition, while the delivery can
	// still be attempted. Empty otherwise.
	Target        string
	TargetHash    [16]byte
	TargetDisplay string
	Platform      Platform

	Outcome       Outcome
	Attempts      int
	NextAttemptAt time.Time
	ClaimToken    string

	FCMMessageID        string
	HTTPStatus          int
	ErrorCode           ErrorCode
	ErrorText           string
	SkippedKnownInvalid bool

	CreatedAt time.Time
	UpdatedAt time.Time
}

// InvalidToken is a token FCM said is dead.
type InvalidToken struct {
	TenantID   string
	TokenHash  [16]byte
	ProviderID string
	Reason     ErrorCode
	FirstSeen  time.Time
	ExpiresAt  time.Time
}

// InvalidTokenTTL is how long a dead token is remembered.
const InvalidTokenTTL = 30 * 24 * time.Hour

// maxHashedOnStack is the longest target hashed without allocating. Tokens
// are well under it; a long condition falls back to a heap copy.
const maxHashedOnStack = 1024

// HashTarget is the first 16 bytes of SHA-256(target): what the database
// keeps instead of a token, and what the dead-token filter is keyed on.
//
// It does not allocate for a target up to maxHashedOnStack bytes.
func HashTarget(target string) [16]byte {
	var sum [sha256.Size]byte
	if len(target) <= maxHashedOnStack {
		var buf [maxHashedOnStack]byte
		n := copy(buf[:], target)
		sum = sha256.Sum256(buf[:n])
	} else {
		sum = sha256.Sum256([]byte(target))
	}
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

// DisplayTarget shortens a token to something a person can match against
// their own records without the whole secret being shown: the first eight
// characters, an ellipsis and the last six. A topic or condition is shown
// whole.
func DisplayTarget(kind TargetKind, target string) string {
	if kind != TargetToken || len(target) <= 20 {
		return target
	}
	return target[:8] + "…" + target[len(target)-6:]
}

// Filter narrows a listing of deliveries.
type Filter struct {
	From, To    time.Time
	ProviderIDs []string
	Outcomes    []Outcome
	ErrorCodes  []ErrorCode
	Platforms   []Platform
	MessageID   string
	RecipientID string
	TargetHash  *[16]byte
	PageSize    int
	// After is the cursor: the created_at and id of the last row of the
	// previous page.
	AfterCreatedAt int64
	AfterID        string
}

// DayCount is one row of the daily statistics.
type DayCount struct {
	ProviderID string
	Day        string
	Outcome    Outcome
	ErrorCode  ErrorCode
	Platform   Platform
	Count      int64
}
