// Package repositories stores WhatsApp providers, templates, sends,
// deliveries and the inbox.
package repositories

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// ErrIdempotencyKeyTaken is returned when a send with the same tenant and
// idempotency key is already stored.
var ErrIdempotencyKeyTaken = errors.New("whatsapp: idempotency key already used")

// ErrProviderNameTaken is returned when a tenant already has a WhatsApp
// provider of that name.
var ErrProviderNameTaken = errors.New("whatsapp: a WhatsApp provider with this name already exists")

// StatusUpdate is a WhatsApp status for one recipient of a Qontak broadcast.
type StatusUpdate struct {
	TenantID    string
	BroadcastID string
	ToNumber    string
	Status      entities.Status
	WaMessageID string
	ErrorText   string
	At          time.Time
}

// InboundMessage is a message to record in a conversation, with what is
// known about the conversation.
type InboundMessage struct {
	TenantID string
	// ConversationID is the id a new conversation gets; an existing one
	// keeps its own.
	ConversationID string
	ProviderID     string
	RoomID         string
	CustomerNumber string
	CustomerName   string
	Cloud          bool
	Message        *entities.ChatMessage
}

// Repository is everything WhatsApp stores. Implementations seal the client
// secret on the way in and open it on the way out.
//
// Every method that takes a tenant is scoped to it. The others serve the
// worker and the webhook receiver, which work across tenants.
type Repository interface {
	ListProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error)
	// GetProvider returns nil when there is none.
	GetProvider(ctx context.Context, tenantID, id string, withSecret bool) (*entities.Provider, error)
	// ProviderByID is the worker's and the webhook's read, with the secret.
	ProviderByID(ctx context.Context, id string) (*entities.Provider, error)
	CreateProvider(ctx context.Context, p *entities.Provider) error
	// UpdateProvider keeps the stored secret when p.ClientSecret is empty.
	UpdateProvider(ctx context.Context, p *entities.Provider) error
	// DeleteProvider deletes the provider, its templates and its inbox.
	// Sends and deliveries stay for the report until retention removes them.
	DeleteProvider(ctx context.Context, tenantID, id string) (bool, error)
	SetProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	SetWebhook(ctx context.Context, tenantID, id, secretHash, baseURL string, at time.Time) error

	// ReplaceTemplates makes the provider's templates exactly ts.
	ReplaceTemplates(ctx context.Context, tenantID, providerID string, ts []*entities.Template) error
	// UpsertTemplate saves one template, as the template webhook reports it.
	UpsertTemplate(ctx context.Context, t *entities.Template) error
	ListTemplates(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error)
	// GetTemplate returns nil when there is none.
	GetTemplate(ctx context.Context, tenantID, providerID, id string) (*entities.Template, error)

	// CreateMessage stores a send and its deliveries in one transaction.
	CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error
	MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	ListMessages(ctx context.Context, tenantID, providerID string, limit int, before time.Time) ([]*entities.Message, error)
	DeliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error)

	// ClaimDue takes up to limit direct deliveries that are due and
	// unclaimed, or whose claim is older than lease.
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Delivery, error)
	// Finish writes an attempt's result and releases the claim, provided the
	// claim is still d.ClaimToken. It reports whether it was.
	Finish(ctx context.Context, d *entities.Delivery) (bool, error)
	// Begin marks a claimed delivery as in flight just before it is sent,
	// and renews its claim, provided the claim is still d.ClaimToken. It
	// reports whether it was. A delivery claimed again while marked in
	// flight was being sent by a worker that died: whether it reached the
	// provider is unknown.
	Begin(ctx context.Context, d *entities.Delivery, now time.Time) (bool, error)
	// Requeue queues failed direct deliveries again.
	Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error)

	// ClaimBulk takes up to limit bulk sends whose next check is due.
	ClaimBulk(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Message, error)
	// FinishBulk writes a bulk send's progress and releases the claim,
	// provided it is still m.ClaimToken.
	FinishBulk(ctx context.Context, m *entities.Message) (bool, error)
	// NoteBulk writes m.BulkError and renews the claim without releasing
	// it, provided it is still m.ClaimToken.
	NoteBulk(ctx context.Context, m *entities.Message, now time.Time) (bool, error)
	// BulkRecipients reads a bulk send's deliveries with their values.
	BulkRecipients(ctx context.Context, messageID string, limit int) ([]*entities.Delivery, error)
	// SettleBulk marks every delivery of a bulk send: accepted under a
	// broadcast, or failed with a reason.
	SettleBulk(ctx context.Context, messageID string, outcome entities.Outcome, broadcastID, errorText string, at time.Time) error

	// ApplyStatus advances the delivery Qontak's broadcast log names, and
	// returns it, or nil when none matches. changed is false when the
	// update said nothing new, such as a webhook delivered twice.
	ApplyStatus(ctx context.Context, u StatusUpdate) (d *entities.Delivery, changed bool, err error)
	// AwaitingStatus lists, across tenants, deliveries the API accepted
	// under a broadcast id whose WhatsApp status is not past sent yet,
	// created in [from, to), oldest first, after the cursor (afterID empty
	// starts at the beginning).
	AwaitingStatus(ctx context.Context, from, to time.Time, afterCreatedAt time.Time, afterID string, limit int) ([]*entities.Delivery, error)

	ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	CountDeliveries(ctx context.Context, tenantID, providerID string, from, to time.Time) (entities.Counts, error)

	// RecordMessage adds a message to its conversation, creating the
	// conversation if need be. A message already recorded (same Qontak id)
	// is not added again; added says which happened.
	RecordMessage(ctx context.Context, in InboundMessage) (conv *entities.Conversation, added bool, err error)
	// ApplyChatStatus advances a chat message's status by its Qontak id, and
	// returns it, or nil when none matches.
	ApplyChatStatus(ctx context.Context, tenantID, qontakID string, s entities.Status, errorText string, at time.Time) (*entities.ChatMessage, error)
	ListConversations(ctx context.Context, tenantID, providerID, query string, limit int, before time.Time) ([]*entities.Conversation, error)
	// SearchChatMessages finds messages whose text, or whose conversation's
	// customer name or number, holds query, newest first; providerID empty
	// is every number of the tenant.
	SearchChatMessages(ctx context.Context, tenantID, providerID, query string, limit int) ([]*entities.ChatMessage, error)
	GetConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error)
	ListChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	MarkConversationRead(ctx context.Context, tenantID, id string) error

	// Prune deletes sends, deliveries and chat messages created before
	// before, and conversations with nothing left.
	Prune(ctx context.Context, before time.Time) (int64, error)
}
