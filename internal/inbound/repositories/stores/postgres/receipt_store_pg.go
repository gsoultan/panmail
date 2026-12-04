package postgres

import (
	"context"
	"errors"

	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/inboundreceipt"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgReceipts is the receipts on PostgreSQL. receipt_store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgReceipts struct {
	ex runtime.DB
}

func (s pgReceipts) insert(ctx context.Context, tenantID, providerID [16]byte, key string, token [16]byte, now int64) (bool, error) {
	ins := inboundreceipt.Create()
	ins.SetTenantID(tenantID)
	ins.SetProviderID(providerID)
	ins.SetDedupeKey(key)
	ins.SetState(stateProcessing)
	ins.SetClaimToken(token)
	ins.SetClaimedAt(now)
	ins.SetCreatedAt(now)
	_, err := ins.DoNothing().Insert(ctx, s.ex)
	if errors.Is(err, runtime.ErrConflict) {
		return false, nil
	}
	return err == nil, err
}

func (s pgReceipts) takeOver(ctx context.Context, tenantID, providerID [16]byte, key string, token [16]byte, now, staleBefore int64) (bool, error) {
	m := inboundreceipt.MutateKey(tenantID, providerID, key)
	m.SetClaimToken(token)
	m.SetClaimedAt(now)
	n, err := inboundreceipt.New().
		TenantIDEq(tenantID).
		ProviderIDEq(providerID).
		DedupeKeyEq(key).
		StateEq(stateProcessing).
		ClaimedAtLt(staleBefore).
		UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

func (s pgReceipts) state(ctx context.Context, tenantID, providerID [16]byte, key string) (string, bool, error) {
	r, ok, err := inboundreceipt.New().
		TenantIDEq(tenantID).
		ProviderIDEq(providerID).
		DedupeKeyEq(key).
		One(ctx, s.ex)
	return r.State, ok, err
}

// settle completes or releases a claim, only while it is still the token's
// and still in flight. A token that matches nothing is not an error: the
// claim was taken over, and the post that took it settles it.
func (s pgReceipts) settle(ctx context.Context, tenantID, providerID, key, token string, done bool) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	pid, err := ids.Lookup(providerID)
	if err != nil {
		return nil
	}
	tok, err := ids.Lookup(token)
	if err != nil {
		return nil
	}
	q := inboundreceipt.New().
		TenantIDEq(tid).
		ProviderIDEq(pid).
		DedupeKeyEq(key).
		ClaimTokenEq(tok).
		StateEq(stateProcessing)
	if done {
		m := inboundreceipt.MutateKey(tid, pid, key)
		m.SetState(stateDone)
		_, err = q.UpdateAll(ctx, s.ex, m)
		return err
	}
	_, err = q.DeleteAll(ctx, s.ex)
	return err
}

func (s pgReceipts) pruneBefore(ctx context.Context, before int64) (int64, error) {
	return inboundreceipt.New().CreatedAtLt(before).DeleteAll(ctx, s.ex)
}
