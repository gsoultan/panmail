package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/webhookdelivery"
	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
	"github.com/gsoultan/panmail/internal/webhook/repositories/stores"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgDeliveryStore is the webhook delivery queue on PostgreSQL.
// delivery_store_lite.gen.go is its SQLite twin; edit this file and run
// `make storm`.
type pgDeliveryStore struct {
	ex runtime.DB
}

// pgWaitingStatuses are the statuses of a notification still owed.
var pgWaitingStatuses = []string{
	string(entities.DeliveryStatusPending),
	string(entities.DeliveryStatusDeferred),
	string(entities.DeliveryStatusSending),
}

func (s pgDeliveryStore) Create(ctx context.Context, d *entities.WebhookDelivery) error {
	id, err := ids.Parse(d.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(d.TenantID)
	if err != nil {
		return err
	}
	wid, err := ids.Parse(d.WebhookID)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	// Normalised here rather than trusted from the caller, so every timestamp
	// this table holds is UTC.
	d.NextAttemptAt = d.NextAttemptAt.UTC()
	d.CreatedAt = d.CreatedAt.UTC()
	if d.Status == "" {
		d.Status = entities.DeliveryStatusPending
	}
	if d.NextAttemptAt.IsZero() {
		d.NextAttemptAt = now
	}

	ins := webhookdelivery.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetWebhookID(wid)
	ins.SetEvent(d.Event)
	ins.SetPayload(string(d.Payload))
	ins.SetStatus(string(d.Status))
	ins.SetAttemptCount(int32(d.AttemptCount))
	ins.SetNextAttemptAt(d.NextAttemptAt)
	ins.SetLastError(d.LastError)
	ins.SetCreatedAt(d.CreatedAt)
	ins.SetUpdatedAt(d.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// ClaimDue claims with one statement and reads the claim back by its token.
// The claim is SQL of its own (pgClaimDueDeliveriesSQL); the read is storm's.
func (s pgDeliveryStore) ClaimDue(ctx context.Context, limit, perSubscription int, leaseFor time.Duration) ([]*entities.WebhookDelivery, error) {
	now := time.Now().UTC()
	token := uuid.New()

	if perSubscription < 1 {
		// No cap is the old, unfair claim; one row each is the fairest
		// reading of a value that cannot mean anything else.
		perSubscription = 1
	}
	var tok [16]byte = token
	if _, err := s.ex.Exec(ctx, pgClaimDueDeliveriesSQL, []any{
		tok, now.Add(leaseFor), now, now, int64(limit), int64(perSubscription),
	}); err != nil {
		return nil, err
	}

	rows, err := webhookdelivery.New().
		ClaimTokenEq(tok).
		Order(webhookdelivery.CreatedAt.Asc()).
		Limit(int64(max(limit, 1))).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	claimed := make([]*entities.WebhookDelivery, 0, len(rows))
	for _, r := range rows {
		d := pgDeliveryFromRow(r)
		d.ClaimToken = token.String()
		claimed = append(claimed, d)
	}
	return claimed, nil
}

// Update releases the claim as it writes the outcome, and only while the row
// still carries the caller's claim token: a worker whose lease ran out must
// not overwrite what the worker that reclaimed the row recorded.
func (s pgDeliveryStore) Update(ctx context.Context, d *entities.WebhookDelivery) error {
	key, err := ids.Lookup(d.ID)
	if err != nil {
		return stores.ErrClaimLost
	}
	tok, err := ids.Lookup(d.ClaimToken)
	if err != nil {
		return stores.ErrClaimLost
	}
	d.UpdatedAt = time.Now().UTC()
	d.NextAttemptAt = d.NextAttemptAt.UTC()

	m := webhookdelivery.MutateKey(key)
	m.SetStatus(string(d.Status))
	m.SetAttemptCount(int32(d.AttemptCount))
	m.SetNextAttemptAt(d.NextAttemptAt)
	m.SetLastError(d.LastError)
	m.SetUpdatedAt(d.UpdatedAt)
	m.SetClaimTokenNull()
	m.SetClaimedUntilNull()
	updated, err := webhookdelivery.New().IDEq(key).ClaimTokenEq(tok).UpdateAll(ctx, s.ex, m)
	if err != nil {
		return err
	}
	if updated == 0 {
		return stores.ErrClaimLost
	}
	d.ClaimToken = ""
	return nil
}

// DeferSubscription pushes a subscription's waiting, unclaimed notifications
// out to until. Nothing is brought forward, and a claimed row is left to the
// worker holding it.
func (s pgDeliveryStore) DeferSubscription(ctx context.Context, webhookID string, until time.Time) error {
	wid, err := ids.Lookup(webhookID)
	if err != nil {
		return nil
	}
	until = until.UTC()
	m := webhookdelivery.MutateKey([16]byte{})
	m.SetNextAttemptAt(until)
	m.SetUpdatedAt(time.Now().UTC())
	_, err = webhookdelivery.New().
		WebhookIDEq(wid).
		StatusIn(string(entities.DeliveryStatusPending), string(entities.DeliveryStatusDeferred)).
		NextAttemptAtLt(until).
		UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgDeliveryStore) Delete(ctx context.Context, id string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = webhookdelivery.New().IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

// PruneTerminal removes delivered and failed notifications last touched
// before olderThan. Failed ones are kept as long as delivered ones because
// they are what an operator consults when a tenant asks why they were never
// told.
func (s pgDeliveryStore) PruneTerminal(ctx context.Context, olderThan time.Time) (int64, error) {
	return webhookdelivery.New().
		StatusIn(string(entities.DeliveryStatusDelivered), string(entities.DeliveryStatusFailed)).
		UpdatedAtLt(olderThan).
		DeleteAll(ctx, s.ex)
}

// Stats reports the depth of the queue and when its oldest notification was
// created. An empty queue has no oldest row, so the time is zero.
func (s pgDeliveryStore) Stats(ctx context.Context) (int64, time.Time, error) {
	waiting := webhookdelivery.New().StatusIn(pgWaitingStatuses...)
	pending, err := waiting.Count(ctx, s.ex)
	if err != nil {
		return 0, time.Time{}, err
	}
	oldest, ok, err := waiting.Order(webhookdelivery.CreatedAt.Asc()).One(ctx, s.ex)
	if err != nil || !ok {
		return pending, time.Time{}, err
	}
	return pending, oldest.CreatedAt, nil
}

func pgDeliveryFromRow(r webhookdelivery.Row) *entities.WebhookDelivery {
	return &entities.WebhookDelivery{
		ID:            ids.String(r.ID),
		TenantID:      ids.String(r.TenantID),
		WebhookID:     ids.String(r.WebhookID),
		Event:         r.Event,
		Payload:       []byte(r.Payload),
		Status:        entities.DeliveryStatus(r.Status),
		AttemptCount:  int(r.AttemptCount),
		NextAttemptAt: r.NextAttemptAt,
		LastError:     r.LastError.V,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}
