package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/repositories"
	"github.com/gsoultan/panmail/internal/push/stats"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/pushdailystat"
	"github.com/gsoultan/panmail/internal/storage/pg/pushdelivery"
	"github.com/gsoultan/panmail/internal/storage/pg/pushinvalidtoken"
	"github.com/gsoultan/panmail/internal/storage/pg/pushmessage"
	"github.com/gsoultan/panmail/internal/storage/pg/pushprovider"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgTables is the push tables on PostgreSQL. store_lite.gen.go is its SQLite
// twin; edit this file and run `make storm`.
type pgTables struct {
	ex runtime.DB
}

// --- providers --------------------------------------------------------------

func pgProviderFromRow(r pushprovider.Row) *entities.Provider {
	return &entities.Provider{
		ID:                     ids.String(r.ID),
		TenantID:               ids.String(r.TenantID),
		Name:                   r.Name,
		ServiceAccountJSON:     r.Credentials,
		ProjectID:              r.ProjectID,
		ClientEmail:            r.ClientEmail,
		KeyID:                  r.KeyID,
		AndroidPriority:        r.AndroidPriority,
		TTLSeconds:             int(r.TtlSeconds),
		RateLimitPerSecond:     int(r.RateLimitPerSecond),
		UnhealthyAfterErrors:   int(r.UnhealthyAfterErrors),
		UnhealthyWindowSeconds: int(r.UnhealthyWindowSeconds),
		Health:                 entities.Health(r.Health),
		HealthSince:            fromMillis(r.HealthSince),
		HealthNote:             r.HealthNote,
		CreatedAt:              fromMillis(r.CreatedAt),
		UpdatedAt:              fromMillis(r.UpdatedAt),
	}
}

func (s pgTables) listProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := pushprovider.New().TenantIDEq(tid).Order(pushprovider.Name.Asc()).Limit(maxProviders).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Provider, len(rows))
	for i, r := range rows {
		out[i] = pgProviderFromRow(r)
	}
	return out, nil
}

func (s pgTables) getProvider(ctx context.Context, tenantID, id string) (*entities.Provider, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	pid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := pushprovider.New().IDEq(pid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgProviderFromRow(r), nil
}

func (s pgTables) providerByID(ctx context.Context, id string) (*entities.Provider, error) {
	pid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := pushprovider.New().IDEq(pid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgProviderFromRow(r), nil
}

func (s pgTables) createProvider(ctx context.Context, p *entities.Provider, sealed string) error {
	id, err := ids.Parse(p.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(p.TenantID)
	if err != nil {
		return err
	}
	ins := pushprovider.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(p.Name)
	ins.SetCredentials(sealed)
	ins.SetProjectID(p.ProjectID)
	ins.SetClientEmail(p.ClientEmail)
	ins.SetKeyID(p.KeyID)
	ins.SetAndroidPriority(p.AndroidPriority)
	ins.SetTtlSeconds(int32(p.TTLSeconds))
	ins.SetRateLimitPerSecond(int32(p.RateLimitPerSecond))
	ins.SetUnhealthyAfterErrors(int32(p.UnhealthyAfterErrors))
	ins.SetUnhealthyWindowSeconds(int32(p.UnhealthyWindowSeconds))
	ins.SetHealth(int16(entities.HealthHealthy))
	ins.SetHealthSince(toMillis(p.CreatedAt))
	ins.SetHealthNote("")
	ins.SetCreatedAt(toMillis(p.CreatedAt))
	ins.SetUpdatedAt(toMillis(p.UpdatedAt))
	if _, err := ins.OnConflictTenantIDName().DoNothing().Insert(ctx, s.ex); err != nil {
		if errors.Is(err, runtime.ErrConflict) {
			return repositories.ErrProviderNameTaken
		}
		return err
	}
	return nil
}

func (s pgTables) updateProvider(ctx context.Context, p *entities.Provider, sealed string) error {
	id, err := ids.Lookup(p.ID)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(p.TenantID)
	if err != nil {
		return nil
	}
	taken, err := pushprovider.New().TenantIDEq(tid).NameEq(p.Name).IDNotEq(id).Exists(ctx, s.ex)
	if err != nil {
		return err
	}
	if taken {
		return repositories.ErrProviderNameTaken
	}
	m := pushprovider.MutateKey(id)
	m.SetName(p.Name)
	if sealed != "" {
		m.SetCredentials(sealed)
		m.SetProjectID(p.ProjectID)
		m.SetClientEmail(p.ClientEmail)
		m.SetKeyID(p.KeyID)
	}
	m.SetAndroidPriority(p.AndroidPriority)
	m.SetTtlSeconds(int32(p.TTLSeconds))
	m.SetRateLimitPerSecond(int32(p.RateLimitPerSecond))
	m.SetUnhealthyAfterErrors(int32(p.UnhealthyAfterErrors))
	m.SetUnhealthyWindowSeconds(int32(p.UnhealthyWindowSeconds))
	m.SetUpdatedAt(toMillis(p.UpdatedAt))
	_, err = pushprovider.New().IDEq(id).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) deleteProvider(ctx context.Context, tenantID, id string) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	pid, err := ids.Lookup(id)
	if err != nil {
		return false, nil
	}
	n, err := pushprovider.New().IDEq(pid).TenantIDEq(tid).DeleteAll(ctx, s.ex)
	return n > 0, err
}

func (s pgTables) setProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	pid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := pushprovider.MutateKey(pid)
	m.SetHealth(int16(h))
	m.SetHealthSince(toMillis(since))
	m.SetHealthNote(note)
	_, err = pushprovider.New().IDEq(pid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) unhealthyProviders(ctx context.Context) ([]*entities.Provider, error) {
	rows, err := pushprovider.New().HealthEq(int16(entities.HealthUnhealthy)).Limit(maxProviders).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Provider, len(rows))
	for i, r := range rows {
		out[i] = pgProviderFromRow(r)
	}
	return out, nil
}

// rotateProviders passes every stored credential to reseal and writes back
// the ones it changes.
func (s pgTables) rotateProviders(ctx context.Context, reseal resealFunc) (int, error) {
	rotated := 0
	q := pushprovider.New().Order(pushprovider.ID.Asc()).Limit(rotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return rotated, err
		}
		for _, r := range rows {
			sealed, changed, err := reseal(ids.String(r.TenantID), r.Credentials)
			if err != nil {
				return rotated, err
			}
			if !changed {
				continue
			}
			m := pushprovider.MutateKey(r.ID)
			m.SetCredentials(sealed)
			if _, err := pushprovider.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
				return rotated, err
			}
			rotated++
		}
		if len(rows) < rotateBatch {
			return rotated, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

// --- messages and deliveries ------------------------------------------------

func pgMessageFromRow(r pushmessage.Row) *entities.Message {
	m := &entities.Message{
		ID:             ids.String(r.ID),
		TenantID:       ids.String(r.TenantID),
		ProviderID:     ids.String(r.ProviderID),
		IdempotencyKey: r.IdempotencyKey,
		RequestHash:    r.RequestHash,
		RecipientID:    r.RecipientID,
		TargetKind:     entities.TargetKind(r.TargetKind),
		Payload:        []byte(r.Payload),
		CreatedAt:      fromMillis(r.CreatedAt),
	}
	if r.Metadata != "" {
		_ = json.Unmarshal([]byte(r.Metadata), &m.Metadata)
	}
	return m
}

func pgDeliveryFromRow(r pushdelivery.Row) *entities.Delivery {
	return &entities.Delivery{
		ID:                  ids.String(r.ID),
		TenantID:            ids.String(r.TenantID),
		MessageID:           ids.String(r.MessageID),
		ProviderID:          ids.String(r.ProviderID),
		RecipientID:         r.RecipientID,
		TargetKind:          entities.TargetKind(r.TargetKind),
		Target:              r.Target,
		TargetHash:          r.TargetHash,
		TargetDisplay:       r.TargetDisplay,
		Platform:            entities.Platform(r.Platform),
		Outcome:             entities.Outcome(r.Outcome),
		Attempts:            int(r.Attempts),
		NextAttemptAt:       fromMillis(r.NextAttemptAt),
		ClaimToken:          r.ClaimToken,
		FCMMessageID:        r.FcmMessageID,
		HTTPStatus:          int(r.HttpStatus),
		ErrorCode:           entities.ErrorCode(r.ErrorCode),
		ErrorText:           r.ErrorText,
		SkippedKnownInvalid: r.SkippedKnownInvalid,
		CreatedAt:           fromMillis(r.CreatedAt),
		UpdatedAt:           fromMillis(r.UpdatedAt),
	}
}

func pgDeliveryRow(d *entities.Delivery) (pushdelivery.Row, error) {
	id, err := ids.Parse(d.ID)
	if err != nil {
		return pushdelivery.Row{}, err
	}
	tid, err := ids.Parse(d.TenantID)
	if err != nil {
		return pushdelivery.Row{}, err
	}
	mid, err := ids.Parse(d.MessageID)
	if err != nil {
		return pushdelivery.Row{}, err
	}
	pid, err := ids.Parse(d.ProviderID)
	if err != nil {
		return pushdelivery.Row{}, err
	}
	return pushdelivery.Row{
		ID:                  id,
		TenantID:            tid,
		MessageID:           mid,
		ProviderID:          pid,
		RecipientID:         d.RecipientID,
		TargetKind:          int16(d.TargetKind),
		Target:              d.Target,
		TargetHash:          d.TargetHash,
		TargetDisplay:       d.TargetDisplay,
		Platform:            int16(d.Platform),
		Outcome:             int16(d.Outcome),
		Attempts:            int32(d.Attempts),
		NextAttemptAt:       toMillis(d.NextAttemptAt),
		FcmMessageID:        d.FCMMessageID,
		HttpStatus:          int16(d.HTTPStatus),
		ErrorCode:           int16(d.ErrorCode),
		ErrorText:           d.ErrorText,
		SkippedKnownInvalid: d.SkippedKnownInvalid,
		CreatedAt:           toMillis(d.CreatedAt),
		UpdatedAt:           toMillis(d.UpdatedAt),
	}, nil
}

func (s pgTables) createMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error {
	id, err := ids.Parse(m.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	pid, err := ids.Parse(m.ProviderID)
	if err != nil {
		return err
	}
	meta := ""
	if len(m.Metadata) > 0 {
		raw, err := json.Marshal(m.Metadata)
		if err != nil {
			return err
		}
		meta = string(raw)
	}
	ops := make([]runtime.BatchOp, 0, len(ds))
	for _, d := range ds {
		row, err := pgDeliveryRow(d)
		if err != nil {
			return err
		}
		ops = append(ops, pushdelivery.InsertOp(row))
	}

	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		ins := pushmessage.Create()
		ins.SetID(id)
		ins.SetTenantID(tid)
		ins.SetProviderID(pid)
		ins.SetIdempotencyKey(m.IdempotencyKey)
		ins.SetRequestHash(m.RequestHash)
		ins.SetRecipientID(m.RecipientID)
		ins.SetTargetKind(int16(m.TargetKind))
		ins.SetPayload(string(m.Payload))
		ins.SetMetadata(meta)
		ins.SetCreatedAt(toMillis(m.CreatedAt))
		if _, err := ins.OnConflictTenantIDIdempotencyKey().DoNothing().Insert(ctx, ex); err != nil {
			if errors.Is(err, runtime.ErrConflict) {
				return repositories.ErrIdempotencyKeyTaken
			}
			return err
		}
		for start := 0; start < len(ops); start += insertBatch {
			end := min(start+insertBatch, len(ops))
			if err := ex.Batch(ctx, ops[start:end], func(_ int, rows runtime.Rows, _ int64, err error) error {
				if rows != nil {
					rows.Close()
				}
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s pgTables) messageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := pushmessage.New().TenantIDEq(tid).IdempotencyKeyEq(key).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

func (s pgTables) getMessage(ctx context.Context, tenantID, id string) (*entities.Message, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := pushmessage.New().IDEq(mid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

func (s pgTables) messagesByID(ctx context.Context, idList []string) (map[string]*entities.Message, error) {
	keys := ids.ParseAll(idList)
	out := make(map[string]*entities.Message, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := pushmessage.New().IDIn(keys...).Limit(int64(len(keys))).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		m := pgMessageFromRow(r)
		out[m.ID] = m
	}
	return out, nil
}

func (s pgTables) deliveriesOf(ctx context.Context, tenantID, messageID string) ([]*entities.Delivery, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil, nil
	}
	rows, err := pushdelivery.New().MessageIDEq(mid).TenantIDEq(tid).
		Order(pushdelivery.CreatedAt.Asc(), pushdelivery.ID.Asc()).
		Limit(maxDeliveriesPerMessage).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) claimDue(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Delivery, error) {
	if _, err := s.ex.Exec(ctx, pgClaimDueSQL, []any{token, now, staleBefore, int64(limit)}); err != nil {
		return nil, err
	}
	rows, err := pushdelivery.New().ClaimTokenEq(token).
		Order(pushdelivery.NextAttemptAt.Asc()).
		Limit(int64(max(limit, 1))).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	id, err := ids.Lookup(d.ID)
	if err != nil {
		return false, nil
	}
	m := pushdelivery.MutateKey(id)
	m.SetOutcome(int16(d.Outcome))
	m.SetAttempts(int32(d.Attempts))
	m.SetNextAttemptAt(toMillis(d.NextAttemptAt))
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetFcmMessageID(d.FCMMessageID)
	m.SetHttpStatus(int16(d.HTTPStatus))
	m.SetErrorCode(int16(d.ErrorCode))
	m.SetErrorText(d.ErrorText)
	m.SetUpdatedAt(toMillis(d.UpdatedAt))
	if !d.Outcome.KeepsTarget() {
		m.SetTarget("")
	}
	n, err := pushdelivery.New().IDEq(id).ClaimTokenEq(d.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

// renewClaim keeps a batch's claim alive. Finished deliveries have no
// token, so only the ones still being worked on move.
func (s pgTables) renewClaim(ctx context.Context, token string, now int64) (int, error) {
	m := pushdelivery.Mutate(pushdelivery.Row{})
	m.SetClaimedAt(now)
	n, err := pushdelivery.New().ClaimTokenEq(token).UpdateAll(ctx, s.ex, m)
	return int(n), err
}

func (s pgTables) requeue(ctx context.Context, tenantID string, idList []string, now int64) (int, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	keys := ids.ParseAll(idList)
	if len(keys) == 0 {
		return 0, nil
	}
	m := pushdelivery.Mutate(pushdelivery.Row{})
	m.SetOutcome(int16(entities.OutcomeQueued))
	m.SetAttempts(0)
	m.SetNextAttemptAt(now)
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetUpdatedAt(now)
	n, err := pushdelivery.New().TenantIDEq(tid).IDIn(keys...).
		OutcomeIn(int16(entities.OutcomeFailed), int16(entities.OutcomeProviderError)).
		TargetNotEq("").
		UpdateAll(ctx, s.ex, m)
	return int(n), err
}

func (s pgTables) listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := pushdelivery.New().TenantIDEq(tid)
	if !f.From.IsZero() {
		q = q.CreatedAtGte(toMillis(f.From))
	}
	if !f.To.IsZero() {
		q = q.CreatedAtLt(toMillis(f.To))
	}
	if len(f.ProviderIDs) > 0 {
		q = q.ProviderIDIn(ids.ParseAll(f.ProviderIDs)...)
	}
	if len(f.Outcomes) > 0 {
		v := make([]int16, len(f.Outcomes))
		for i, o := range f.Outcomes {
			v[i] = int16(o)
		}
		q = q.OutcomeIn(v...)
	}
	if len(f.ErrorCodes) > 0 {
		v := make([]int16, len(f.ErrorCodes))
		for i, c := range f.ErrorCodes {
			v[i] = int16(c)
		}
		q = q.ErrorCodeIn(v...)
	}
	if len(f.Platforms) > 0 {
		v := make([]int16, len(f.Platforms))
		for i, p := range f.Platforms {
			v[i] = int16(p)
		}
		q = q.PlatformIn(v...)
	}
	if f.MessageID != "" {
		mid, err := ids.Lookup(f.MessageID)
		if err != nil {
			return nil, nil
		}
		q = q.MessageIDEq(mid)
	}
	if f.RecipientID != "" {
		q = q.RecipientIDEq(f.RecipientID)
	}
	if f.TargetHash != nil {
		q = q.TargetHashEq(*f.TargetHash)
	}
	q = q.Order(pushdelivery.CreatedAt.Desc(), pushdelivery.ID.Desc())
	if f.AfterID != "" {
		aid, err := ids.Lookup(f.AfterID)
		if err == nil {
			q = q.After(pushdelivery.Row{ID: aid, CreatedAt: f.AfterCreatedAt})
		}
	}
	rows, err := q.Limit(int64(f.PageSize)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) countPending(ctx context.Context, tenantID string, providerIDs []string) (int64, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	q := pushdelivery.New().TenantIDEq(tid).
		OutcomeIn(int16(entities.OutcomeQueued), int16(entities.OutcomeRetrying))
	if len(providerIDs) > 0 {
		q = q.ProviderIDIn(ids.ParseAll(providerIDs)...)
	}
	return q.Count(ctx, s.ex)
}

// --- dead tokens ------------------------------------------------------------

func (s pgTables) addInvalidToken(ctx context.Context, t *entities.InvalidToken) error {
	tid, err := ids.Parse(t.TenantID)
	if err != nil {
		return err
	}
	pid, err := ids.Parse(t.ProviderID)
	if err != nil {
		return err
	}
	ins := pushinvalidtoken.Create()
	ins.SetTenantID(tid)
	ins.SetTokenHash(t.TokenHash)
	ins.SetProviderID(pid)
	ins.SetReason(int16(t.Reason))
	ins.SetFirstSeen(toMillis(t.FirstSeen))
	ins.SetExpiresAt(toMillis(t.ExpiresAt))
	_, err = ins.OnConflictTenantIDTokenHash().DoNothing().Insert(ctx, s.ex)
	if !errors.Is(err, runtime.ErrConflict) {
		return err
	}
	// Seen again: keep when it was first seen, push the expiry out.
	m := pushinvalidtoken.MutateKey(tid, t.TokenHash)
	m.SetReason(int16(t.Reason))
	m.SetExpiresAt(toMillis(t.ExpiresAt))
	_, err = pushinvalidtoken.New().TenantIDEq(tid).TokenHashEq(t.TokenHash).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) isInvalidToken(ctx context.Context, tenantID string, hash [16]byte, now int64) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	return pushinvalidtoken.New().TenantIDEq(tid).TokenHashEq(hash).ExpiresAtGt(now).Exists(ctx, s.ex)
}

func (s pgTables) invalidTokenHashes(ctx context.Context, now int64) ([][16]byte, error) {
	var out [][16]byte
	q := pushinvalidtoken.New().ExpiresAtGt(now).
		Order(pushinvalidtoken.TenantID.Asc(), pushinvalidtoken.TokenHash.Asc()).
		Limit(rotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, r.TokenHash)
		}
		if len(rows) < rotateBatch || len(out) >= maxFilterLoad {
			return out, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

func (s pgTables) listInvalidTokens(ctx context.Context, tenantID string, now int64, limit int, after *[16]byte) ([]*entities.InvalidToken, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := pushinvalidtoken.New().TenantIDEq(tid).ExpiresAtGt(now).Order(pushinvalidtoken.TokenHash.Asc())
	if after != nil {
		q = q.After(pushinvalidtoken.Row{TokenHash: *after})
	}
	rows, err := q.Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.InvalidToken, len(rows))
	for i, r := range rows {
		out[i] = &entities.InvalidToken{
			TenantID:   tenantID,
			TokenHash:  r.TokenHash,
			ProviderID: ids.String(r.ProviderID),
			Reason:     entities.ErrorCode(r.Reason),
			FirstSeen:  fromMillis(r.FirstSeen),
			ExpiresAt:  fromMillis(r.ExpiresAt),
		}
	}
	return out, nil
}

func (s pgTables) deleteInvalidToken(ctx context.Context, tenantID string, hash [16]byte) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	n, err := pushinvalidtoken.New().TenantIDEq(tid).TokenHashEq(hash).DeleteAll(ctx, s.ex)
	return n > 0, err
}

// --- statistics -------------------------------------------------------------

func (s pgTables) addDailyStats(ctx context.Context, rows []stats.Row) error {
	ops := make([]runtime.BatchOp, 0, len(rows))
	for _, r := range rows {
		tid, err := ids.Parse(r.TenantID)
		if err != nil {
			continue
		}
		pid, err := ids.Parse(r.ProviderID)
		if err != nil {
			continue
		}
		ins := pushdailystat.Create()
		ins.SetTenantID(tid)
		ins.SetProviderID(pid)
		ins.SetDay(r.Day)
		ins.SetOutcome(int16(r.Outcome))
		ins.SetErrorCode(int16(r.ErrorCode))
		ins.SetPlatform(int16(r.Platform))
		ins.SetCount(r.Count)
		ins.AddCountOnConflict(r.Count)
		op, err := ins.OnConflictTenantIDProviderIDDayOutcomeErrorCodePlatform().Op()
		if err != nil {
			return err
		}
		ops = append(ops, op)
	}
	if len(ops) == 0 {
		return nil
	}
	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		return ex.Batch(ctx, ops, func(_ int, rows runtime.Rows, _ int64, err error) error {
			if rows != nil {
				rows.Close()
			}
			return err
		})
	})
}

func (s pgTables) dailyStats(ctx context.Context, tenantID string, providerIDs []string, fromDay, toDay string) ([]entities.DayCount, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := pushdailystat.New().TenantIDEq(tid).DayGte(fromDay).DayLte(toDay)
	if len(providerIDs) > 0 {
		q = q.ProviderIDIn(ids.ParseAll(providerIDs)...)
	}
	rows, err := q.Limit(maxStatRows).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]entities.DayCount, len(rows))
	for i, r := range rows {
		out[i] = entities.DayCount{
			ProviderID: ids.String(r.ProviderID),
			Day:        r.Day,
			Outcome:    entities.Outcome(r.Outcome),
			ErrorCode:  entities.ErrorCode(r.ErrorCode),
			Platform:   entities.Platform(r.Platform),
			Count:      r.Count,
		}
	}
	return out, nil
}

// --- retention --------------------------------------------------------------

func (s pgTables) prune(ctx context.Context, acceptedBefore, otherBefore, now int64, statsBefore string) (int64, error) {
	var total int64
	n, err := pushdelivery.New().OutcomeEq(int16(entities.OutcomeAccepted)).CreatedAtLt(acceptedBefore).DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	// Anything still queued or retrying is kept, however old: deleting it
	// would drop a push nobody decided not to send.
	n, err = pushdelivery.New().CreatedAtLt(otherBefore).
		OutcomeNotIn(int16(entities.OutcomeQueued), int16(entities.OutcomeRetrying)).
		DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	if _, err := s.ex.Exec(ctx, pruneMessagesSQL, []any{otherBefore}); err != nil {
		return total, err
	}
	n, err = pushinvalidtoken.New().ExpiresAtLte(now).DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	n, err = pushdailystat.New().DayLt(statsBefore).DeleteAll(ctx, s.ex)
	total += n
	return total, err
}
