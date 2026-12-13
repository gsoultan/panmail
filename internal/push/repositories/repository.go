// Package repositories stores push providers, messages, deliveries, dead
// tokens and the daily counts.
package repositories

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/stats"
)

// ErrIdempotencyKeyTaken is returned when a message with the same tenant and
// idempotency key is already stored.
var ErrIdempotencyKeyTaken = errors.New("push: idempotency key already used")

// ErrProviderNameTaken is returned when a tenant already has a push provider
// of that name.
var ErrProviderNameTaken = errors.New("push: a push provider with this name already exists")

// Repository is everything push stores. Implementations seal the service
// account on the way in and open it on the way out, so nothing above this
// interface handles ciphertext.
//
// Every method that takes a tenant is scoped to it. The ones that do not are
// for the background worker, which serves every tenant.
type Repository interface {
	ListProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error)
	// GetProvider returns nil when there is none. withSecret decides whether
	// the service account is opened.
	GetProvider(ctx context.Context, tenantID, id string, withSecret bool) (*entities.Provider, error)
	// ProviderByID is the worker's read, unscoped, with the secret.
	ProviderByID(ctx context.Context, id string) (*entities.Provider, error)
	CreateProvider(ctx context.Context, p *entities.Provider) error
	// UpdateProvider keeps the stored secret when p.ServiceAccountJSON is
	// empty.
	UpdateProvider(ctx context.Context, p *entities.Provider) error
	DeleteProvider(ctx context.Context, tenantID, id string) (bool, error)
	SetProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	UnhealthyProviders(ctx context.Context) ([]*entities.Provider, error)

	// CreateMessage stores a message and its deliveries in one transaction.
	CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error
	MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	// MessagesByID is the worker's read of the payloads for a batch.
	MessagesByID(ctx context.Context, ids []string) (map[string]*entities.Message, error)
	DeliveriesOf(ctx context.Context, tenantID, messageID string) ([]*entities.Delivery, error)

	// ClaimDue takes up to limit deliveries that are due and unclaimed, or
	// whose claim is older than lease.
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Delivery, error)
	// Finish writes an attempt's result and releases the claim, provided
	// the claim is still d.ClaimToken. It reports whether it was.
	Finish(ctx context.Context, d *entities.Delivery) (bool, error)
	// RenewClaim moves the claim time of every delivery still claimed
	// under token to now, so a batch that is still being sent is not taken
	// over. It reports how many it moved.
	RenewClaim(ctx context.Context, token string, now time.Time) (int, error)
	// Requeue queues final, retryable deliveries again.
	Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error)

	ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	// CountPending counts queued and retrying deliveries.
	CountPending(ctx context.Context, tenantID string, providerIDs []string) (int64, error)

	// AddInvalidToken records a dead token, or extends one already recorded.
	AddInvalidToken(ctx context.Context, t *entities.InvalidToken) error
	IsInvalidToken(ctx context.Context, tenantID string, hash [16]byte, now time.Time) (bool, error)
	// InvalidTokenHashes reads every live dead-token hash, for the filter.
	InvalidTokenHashes(ctx context.Context, now time.Time) ([][16]byte, error)
	ListInvalidTokens(ctx context.Context, tenantID string, now time.Time, limit int, after *[16]byte) ([]*entities.InvalidToken, error)
	DeleteInvalidToken(ctx context.Context, tenantID string, hash [16]byte) (bool, error)

	AddDailyStats(ctx context.Context, rows []stats.Row) error
	DailyStats(ctx context.Context, tenantID string, providerIDs []string, fromDay, toDay string) ([]entities.DayCount, error)

	// Prune deletes what retention allows: accepted deliveries before
	// acceptedBefore, everything else and the messages before otherBefore,
	// expired dead tokens, and statistics before statsBefore.
	Prune(ctx context.Context, acceptedBefore, otherBefore, now time.Time, statsBefore string) (int64, error)
}
