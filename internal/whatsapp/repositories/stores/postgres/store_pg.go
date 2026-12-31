package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsappchatmessage"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsappconversation"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsappdelivery"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsappmessage"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsappprovider"
	"github.com/gsoultan/panmail/internal/storage/pg/whatsapptemplate"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgTables is the WhatsApp tables on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgTables struct {
	ex runtime.DB
}

// --- providers --------------------------------------------------------------

func pgProviderFromRow(r whatsappprovider.Row) *entities.Provider {
	return &entities.Provider{
		ID:                   ids.String(r.ID),
		TenantID:             ids.String(r.TenantID),
		Name:                 r.Name,
		Kind:                 entities.Kind(r.Kind).Or0(),
		ClientID:             r.ClientID,
		ClientSecret:         r.Credentials,
		BaseURL:              r.BaseURL,
		ChannelIntegrationID: r.ChannelIntegrationID,
		PhoneNumber:          r.PhoneNumber,
		AccountName:          r.AccountName,
		Cloud:                r.Cloud,
		RateLimitPerMinute:   int(r.RateLimitPerMinute),
		WebhookSecretHash:    r.WebhookSecretHash,
		WebhookBaseURL:       r.WebhookBaseURL,
		WebhookConnectedAt:   fromMillis(r.WebhookConnectedAt),
		Health:               entities.Health(r.Health),
		HealthSince:          fromMillis(r.HealthSince),
		HealthNote:           r.HealthNote,
		CreatedAt:            fromMillis(r.CreatedAt),
		UpdatedAt:            fromMillis(r.UpdatedAt),
	}
}

func (s pgTables) listProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := whatsappprovider.New().TenantIDEq(tid).Order(whatsappprovider.Name.Asc()).Limit(maxProviders).List(ctx, s.ex)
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
	r, ok, err := whatsappprovider.New().IDEq(pid).TenantIDEq(tid).One(ctx, s.ex)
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
	r, ok, err := whatsappprovider.New().IDEq(pid).One(ctx, s.ex)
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
	ins := whatsappprovider.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(p.Name)
	ins.SetKind(int16(p.Kind.Or0()))
	ins.SetClientID(p.ClientID)
	ins.SetCredentials(sealed)
	ins.SetBaseURL(p.BaseURL)
	ins.SetChannelIntegrationID(p.ChannelIntegrationID)
	ins.SetPhoneNumber(p.PhoneNumber)
	ins.SetAccountName(p.AccountName)
	ins.SetCloud(p.Cloud)
	ins.SetRateLimitPerMinute(int32(p.RateLimitPerMinute))
	ins.SetWebhookSecretHash("")
	ins.SetWebhookBaseURL("")
	ins.SetWebhookConnectedAt(0)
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
	taken, err := whatsappprovider.New().TenantIDEq(tid).NameEq(p.Name).IDNotEq(id).Exists(ctx, s.ex)
	if err != nil {
		return err
	}
	if taken {
		return repositories.ErrProviderNameTaken
	}
	m := whatsappprovider.MutateKey(id)
	m.SetName(p.Name)
	m.SetClientID(p.ClientID)
	if sealed != "" {
		m.SetCredentials(sealed)
	}
	m.SetBaseURL(p.BaseURL)
	m.SetChannelIntegrationID(p.ChannelIntegrationID)
	m.SetPhoneNumber(p.PhoneNumber)
	m.SetAccountName(p.AccountName)
	m.SetCloud(p.Cloud)
	m.SetRateLimitPerMinute(int32(p.RateLimitPerMinute))
	m.SetUpdatedAt(toMillis(p.UpdatedAt))
	_, err = whatsappprovider.New().IDEq(id).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// deleteProvider removes the provider with its templates and inbox (chat
// messages go with their conversations). Sends stay for the report.
func (s pgTables) deleteProvider(ctx context.Context, tenantID, id string) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	pid, err := ids.Lookup(id)
	if err != nil {
		return false, nil
	}
	deleted := false
	err = runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		n, err := whatsappprovider.New().IDEq(pid).TenantIDEq(tid).DeleteAll(ctx, ex)
		if err != nil || n == 0 {
			return err
		}
		deleted = true
		if _, err := whatsapptemplate.New().ProviderIDEq(pid).TenantIDEq(tid).DeleteAll(ctx, ex); err != nil {
			return err
		}
		_, err = whatsappconversation.New().ProviderIDEq(pid).TenantIDEq(tid).DeleteAll(ctx, ex)
		return err
	})
	return deleted, err
}

func (s pgTables) setProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	pid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := whatsappprovider.MutateKey(pid)
	m.SetHealth(int16(h))
	m.SetHealthSince(toMillis(since))
	m.SetHealthNote(note)
	_, err = whatsappprovider.New().IDEq(pid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) setWebhook(ctx context.Context, tenantID, id, hash, baseURL string, at time.Time) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	pid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := whatsappprovider.MutateKey(pid)
	m.SetWebhookSecretHash(hash)
	m.SetWebhookBaseURL(baseURL)
	m.SetWebhookConnectedAt(toMillis(at))
	_, err = whatsappprovider.New().IDEq(pid).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// rotateProviders passes every stored secret to reseal and writes back the
// ones it changes.
func (s pgTables) rotateProviders(ctx context.Context, reseal resealFunc) (int, error) {
	rotated := 0
	q := whatsappprovider.New().Order(whatsappprovider.ID.Asc()).Limit(rotateBatch)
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
			m := whatsappprovider.MutateKey(r.ID)
			m.SetCredentials(sealed)
			if _, err := whatsappprovider.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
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

// --- templates --------------------------------------------------------------

func pgTemplateFromRow(r whatsapptemplate.Row) *entities.Template {
	return &entities.Template{
		ProviderID: ids.String(r.ProviderID),
		ID:         r.ID,
		TenantID:   ids.String(r.TenantID),
		Name:       r.Name,
		Language:   r.Language,
		Category:   r.Category,
		Status:     r.Status,
		Body:       r.Body,
		Header:     r.Header,
		Footer:     r.Footer,
		Buttons:    r.Buttons,
		Variables:  int(r.Variables),
		UpdatedAt:  fromMillis(r.UpdatedAt),
	}
}

func pgTemplateInsert(t *entities.Template) (*whatsapptemplate.Ins, error) {
	pid, err := ids.Parse(t.ProviderID)
	if err != nil {
		return nil, err
	}
	tid, err := ids.Parse(t.TenantID)
	if err != nil {
		return nil, err
	}
	ins := whatsapptemplate.Create()
	ins.SetProviderID(pid)
	ins.SetID(t.ID)
	ins.SetTenantID(tid)
	ins.SetName(t.Name)
	ins.SetLanguage(t.Language)
	ins.SetCategory(t.Category)
	ins.SetStatus(t.Status)
	ins.SetBody(t.Body)
	ins.SetHeader(t.Header)
	ins.SetFooter(t.Footer)
	ins.SetButtons(t.Buttons)
	ins.SetVariables(int16(t.Variables))
	ins.SetUpdatedAt(toMillis(t.UpdatedAt))
	return &ins, nil
}

func (s pgTables) replaceTemplates(ctx context.Context, tenantID, providerID string, ts []*entities.Template) error {
	tid, err := ids.Parse(tenantID)
	if err != nil {
		return err
	}
	pid, err := ids.Parse(providerID)
	if err != nil {
		return err
	}
	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		if _, err := whatsapptemplate.New().ProviderIDEq(pid).TenantIDEq(tid).DeleteAll(ctx, ex); err != nil {
			return err
		}
		for _, t := range ts {
			ins, err := pgTemplateInsert(t)
			if err != nil {
				return err
			}
			if _, err := ins.OnConflictProviderIDID().Insert(ctx, ex); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s pgTables) upsertTemplate(ctx context.Context, t *entities.Template) error {
	ins, err := pgTemplateInsert(t)
	if err != nil {
		return err
	}
	_, err = ins.OnConflictProviderIDID().Insert(ctx, s.ex)
	return err
}

func (s pgTables) listTemplates(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	pid, err := ids.Lookup(providerID)
	if err != nil {
		return nil, nil
	}
	rows, err := whatsapptemplate.New().ProviderIDEq(pid).TenantIDEq(tid).
		Order(whatsapptemplate.Name.Asc(), whatsapptemplate.Language.Asc(), whatsapptemplate.ID.Asc()).
		Limit(maxTemplates).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Template, len(rows))
	for i, r := range rows {
		out[i] = pgTemplateFromRow(r)
	}
	return out, nil
}

func (s pgTables) getTemplate(ctx context.Context, tenantID, providerID, id string) (*entities.Template, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	pid, err := ids.Lookup(providerID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := whatsapptemplate.New().ProviderIDEq(pid).IDEq(id).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgTemplateFromRow(r), nil
}

// --- sends and deliveries ---------------------------------------------------

func pgMessageFromRow(r whatsappmessage.Row) *entities.Message {
	m := &entities.Message{
		ID:             ids.String(r.ID),
		TenantID:       ids.String(r.TenantID),
		ProviderID:     ids.String(r.ProviderID),
		IdempotencyKey: r.IdempotencyKey,
		RequestHash:    r.RequestHash,
		Name:           r.Name,
		Mode:           entities.Mode(r.Mode),
		TemplateID:     r.TemplateID,
		TemplateName:   r.TemplateName,
		Language:       r.Language,
		Recipients:     int(r.Recipients),
		BroadcastID:    r.BroadcastID,
		ContactListID:  r.ContactListID,
		BulkState:      entities.BulkState(r.BulkState),
		BulkError:      r.BulkError,
		BulkParams:     r.BulkParams,
		SendAt:         fromMillis(r.SendAt),
		NextCheckAt:    fromMillis(r.NextCheckAt),
		ClaimToken:     r.ClaimToken,
		CreatedAt:      fromMillis(r.CreatedAt),
		UpdatedAt:      fromMillis(r.UpdatedAt),
	}
	if r.Metadata != "" {
		_ = json.Unmarshal([]byte(r.Metadata), &m.Metadata)
	}
	return m
}

func pgDeliveryFromRow(r whatsappdelivery.Row) *entities.Delivery {
	d := &entities.Delivery{
		ID:            ids.String(r.ID),
		TenantID:      ids.String(r.TenantID),
		MessageID:     ids.String(r.MessageID),
		ProviderID:    ids.String(r.ProviderID),
		ToNumber:      r.ToNumber,
		ToName:        r.ToName,
		Outcome:       entities.Outcome(r.Outcome),
		Status:        entities.Status(r.Status),
		StatusAt:      fromMillis(r.StatusAt),
		Attempts:      int(r.Attempts),
		NextAttemptAt: fromMillis(r.NextAttemptAt),
		ClaimToken:    r.ClaimToken,
		BroadcastID:   r.BroadcastID,
		WaMessageID:   r.WaMessageID,
		HTTPStatus:    int(r.HttpStatus),
		ErrorText:     r.ErrorText,
		CreatedAt:     fromMillis(r.CreatedAt),
		UpdatedAt:     fromMillis(r.UpdatedAt),
	}
	if r.Params != "" {
		_ = json.Unmarshal([]byte(r.Params), &d.Params)
	}
	return d
}

func pgDeliveryRow(d *entities.Delivery) (whatsappdelivery.Row, error) {
	id, err := ids.Parse(d.ID)
	if err != nil {
		return whatsappdelivery.Row{}, err
	}
	tid, err := ids.Parse(d.TenantID)
	if err != nil {
		return whatsappdelivery.Row{}, err
	}
	mid, err := ids.Parse(d.MessageID)
	if err != nil {
		return whatsappdelivery.Row{}, err
	}
	pid, err := ids.Parse(d.ProviderID)
	if err != nil {
		return whatsappdelivery.Row{}, err
	}
	params, err := encodeMap(d.Params)
	if err != nil {
		return whatsappdelivery.Row{}, err
	}
	return whatsappdelivery.Row{
		ID:            id,
		TenantID:      tid,
		MessageID:     mid,
		ProviderID:    pid,
		ToNumber:      d.ToNumber,
		ToName:        d.ToName,
		Params:        params,
		Outcome:       int16(d.Outcome),
		Status:        int16(d.Status),
		StatusAt:      toMillis(d.StatusAt),
		Attempts:      int32(d.Attempts),
		NextAttemptAt: toMillis(d.NextAttemptAt),
		BroadcastID:   d.BroadcastID,
		WaMessageID:   d.WaMessageID,
		HttpStatus:    int16(d.HTTPStatus),
		ErrorText:     d.ErrorText,
		CreatedAt:     toMillis(d.CreatedAt),
		UpdatedAt:     toMillis(d.UpdatedAt),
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
	meta, err := encodeMap(m.Metadata)
	if err != nil {
		return err
	}
	ops := make([]runtime.BatchOp, 0, len(ds))
	for _, d := range ds {
		row, err := pgDeliveryRow(d)
		if err != nil {
			return err
		}
		ops = append(ops, whatsappdelivery.InsertOp(row))
	}

	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		ins := whatsappmessage.Create()
		ins.SetID(id)
		ins.SetTenantID(tid)
		ins.SetProviderID(pid)
		ins.SetIdempotencyKey(m.IdempotencyKey)
		ins.SetRequestHash(m.RequestHash)
		ins.SetName(m.Name)
		ins.SetMode(int16(m.Mode))
		ins.SetTemplateID(m.TemplateID)
		ins.SetTemplateName(m.TemplateName)
		ins.SetLanguage(m.Language)
		ins.SetRecipients(int32(m.Recipients))
		ins.SetBroadcastID(m.BroadcastID)
		ins.SetContactListID(m.ContactListID)
		ins.SetBulkState(int16(m.BulkState))
		ins.SetBulkError(m.BulkError)
		ins.SetBulkParams(m.BulkParams)
		ins.SetSendAt(toMillis(m.SendAt))
		ins.SetNextCheckAt(toMillis(m.NextCheckAt))
		ins.SetClaimToken("")
		ins.SetClaimedAt(0)
		ins.SetMetadata(meta)
		ins.SetCreatedAt(toMillis(m.CreatedAt))
		ins.SetUpdatedAt(toMillis(m.UpdatedAt))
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
	r, ok, err := whatsappmessage.New().TenantIDEq(tid).IdempotencyKeyEq(key).One(ctx, s.ex)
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
	r, ok, err := whatsappmessage.New().IDEq(mid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

func (s pgTables) listMessages(ctx context.Context, tenantID, providerID string, limit int, before time.Time) ([]*entities.Message, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := whatsappmessage.New().TenantIDEq(tid)
	if providerID != "" {
		pid, err := ids.Lookup(providerID)
		if err != nil {
			return nil, nil
		}
		q = q.ProviderIDEq(pid)
	}
	if !before.IsZero() {
		q = q.CreatedAtLt(toMillis(before))
	}
	rows, err := q.Order(whatsappmessage.CreatedAt.Desc(), whatsappmessage.ID.Desc()).Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Message, len(rows))
	for i, r := range rows {
		out[i] = pgMessageFromRow(r)
	}
	return out, nil
}

func (s pgTables) deliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil, nil
	}
	rows, err := whatsappdelivery.New().MessageIDEq(mid).TenantIDEq(tid).
		Order(whatsappdelivery.CreatedAt.Asc(), whatsappdelivery.ID.Asc()).
		Limit(int64(limit)).List(ctx, s.ex)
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
	rows, err := whatsappdelivery.New().ClaimTokenEq(token).
		Order(whatsappdelivery.NextAttemptAt.Asc()).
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
	m := whatsappdelivery.MutateKey(id)
	m.SetOutcome(int16(d.Outcome))
	m.SetAttempts(int32(d.Attempts))
	m.SetNextAttemptAt(toMillis(d.NextAttemptAt))
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetBroadcastID(d.BroadcastID)
	m.SetHttpStatus(int16(d.HTTPStatus))
	m.SetErrorText(d.ErrorText)
	m.SetUpdatedAt(toMillis(d.UpdatedAt))
	if d.Outcome == entities.OutcomeAccepted {
		// The values have reached Qontak; Panmail need not keep them.
		m.SetParams("")
	}
	n, err := whatsappdelivery.New().IDEq(id).ClaimTokenEq(d.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

// begin marks a delivery in flight (http_status entities.HTTPInFlight) and
// renews its claim, under the claim token.
func (s pgTables) begin(ctx context.Context, d *entities.Delivery, now int64) (bool, error) {
	id, err := ids.Lookup(d.ID)
	if err != nil {
		return false, nil
	}
	m := whatsappdelivery.MutateKey(id)
	m.SetHttpStatus(entities.HTTPInFlight)
	m.SetClaimedAt(now)
	n, err := whatsappdelivery.New().IDEq(id).ClaimTokenEq(d.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

// requeue queues failed direct deliveries again. A bulk delivery cannot be
// requeued on its own: it went as part of one Qontak broadcast.
func (s pgTables) requeue(ctx context.Context, tenantID string, idList []string, now int64) (int, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	keys := ids.ParseAll(idList)
	if len(keys) == 0 {
		return 0, nil
	}
	m := whatsappdelivery.Mutate(whatsappdelivery.Row{})
	m.SetOutcome(int16(entities.OutcomeQueued))
	m.SetStatus(int16(entities.StatusNone))
	m.SetAttempts(0)
	m.SetNextAttemptAt(now)
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetUpdatedAt(now)
	n, err := whatsappdelivery.New().TenantIDEq(tid).IDIn(keys...).
		OutcomeEq(int16(entities.OutcomeFailed)).
		ParamsNotEq("").
		UpdateAll(ctx, s.ex, m)
	return int(n), err
}

func (s pgTables) claimBulk(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Message, error) {
	if _, err := s.ex.Exec(ctx, pgClaimBulkSQL, []any{token, now, staleBefore, int64(limit)}); err != nil {
		return nil, err
	}
	rows, err := whatsappmessage.New().ClaimTokenEq(token).
		Order(whatsappmessage.NextCheckAt.Asc()).
		Limit(int64(max(limit, 1))).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Message, len(rows))
	for i, r := range rows {
		out[i] = pgMessageFromRow(r)
	}
	return out, nil
}

func (s pgTables) finishBulk(ctx context.Context, msg *entities.Message) (bool, error) {
	id, err := ids.Lookup(msg.ID)
	if err != nil {
		return false, nil
	}
	m := whatsappmessage.MutateKey(id)
	m.SetBulkState(int16(msg.BulkState))
	m.SetBulkError(msg.BulkError)
	m.SetBroadcastID(msg.BroadcastID)
	m.SetContactListID(msg.ContactListID)
	m.SetNextCheckAt(toMillis(msg.NextCheckAt))
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetUpdatedAt(toMillis(msg.UpdatedAt))
	n, err := whatsappmessage.New().IDEq(id).ClaimTokenEq(msg.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

// noteBulk writes a bulk send's note and renews its claim, keeping it.
func (s pgTables) noteBulk(ctx context.Context, msg *entities.Message, now int64) (bool, error) {
	id, err := ids.Lookup(msg.ID)
	if err != nil {
		return false, nil
	}
	m := whatsappmessage.MutateKey(id)
	m.SetBulkError(msg.BulkError)
	m.SetClaimedAt(now)
	m.SetUpdatedAt(now)
	n, err := whatsappmessage.New().IDEq(id).ClaimTokenEq(msg.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

func (s pgTables) bulkRecipients(ctx context.Context, messageID string, limit int) ([]*entities.Delivery, error) {
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil, nil
	}
	rows, err := whatsappdelivery.New().MessageIDEq(mid).
		Order(whatsappdelivery.CreatedAt.Asc(), whatsappdelivery.ID.Asc()).
		Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) settleBulk(ctx context.Context, messageID string, outcome entities.Outcome, broadcastID, errorText string, at time.Time) error {
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil
	}
	m := whatsappdelivery.Mutate(whatsappdelivery.Row{})
	m.SetOutcome(int16(outcome))
	m.SetBroadcastID(broadcastID)
	m.SetErrorText(errorText)
	m.SetParams("")
	m.SetAttempts(1)
	m.SetUpdatedAt(toMillis(at))
	_, err = whatsappdelivery.New().MessageIDEq(mid).
		OutcomeIn(int16(entities.OutcomeQueued), int16(entities.OutcomeRetrying)).
		UpdateAll(ctx, s.ex, m)
	return err
}

// applyStatus advances one delivery's WhatsApp status. The read and the
// write race other webhooks for the same delivery; the write is guarded by
// the status read, so a lost race re-reads and tries again.
func (s pgTables) applyStatus(ctx context.Context, u repositories.StatusUpdate) (*entities.Delivery, bool, error) {
	tid, err := ids.Lookup(u.TenantID)
	if err != nil || u.BroadcastID == "" || u.ToNumber == "" {
		return nil, false, nil
	}
	for range 3 {
		r, ok, err := whatsappdelivery.New().BroadcastIDEq(u.BroadcastID).ToNumberEq(u.ToNumber).TenantIDEq(tid).
			Order(whatsappdelivery.CreatedAt.Desc()).One(ctx, s.ex)
		if err != nil || !ok {
			return nil, false, err
		}
		d := pgDeliveryFromRow(r)
		next := d.Status.Advance(u.Status)
		if next == d.Status && (u.WaMessageID == "" || u.WaMessageID == d.WaMessageID) {
			return d, false, nil
		}
		m := whatsappdelivery.MutateKey(r.ID)
		m.SetStatus(int16(next))
		m.SetStatusAt(toMillis(u.At))
		if u.WaMessageID != "" {
			m.SetWaMessageID(u.WaMessageID)
			d.WaMessageID = u.WaMessageID
		}
		if next == entities.StatusFailed && u.ErrorText != "" {
			m.SetErrorText(u.ErrorText)
			d.ErrorText = u.ErrorText
		}
		m.SetUpdatedAt(toMillis(u.At))
		n, err := whatsappdelivery.New().IDEq(r.ID).StatusEq(r.Status).UpdateAll(ctx, s.ex, m)
		if err != nil {
			return nil, false, err
		}
		if n == 1 {
			d.Status = next
			d.StatusAt = u.At
			d.UpdatedAt = u.At
			return d, true, nil
		}
	}
	return nil, false, errors.New("delivery status kept changing")
}

// awaitingStatus serves the worker's status check, across tenants.
func (s pgTables) awaitingStatus(ctx context.Context, from, to, afterCreatedAt time.Time, afterID string, limit int) ([]*entities.Delivery, error) {
	q := whatsappdelivery.New().OutcomeEq(int16(entities.OutcomeAccepted)).
		StatusIn(int16(entities.StatusNone), int16(entities.StatusPending), int16(entities.StatusSent)).
		BroadcastIDNotEq("").
		CreatedAtGte(toMillis(from)).CreatedAtLt(toMillis(to)).
		Order(whatsappdelivery.CreatedAt.Asc(), whatsappdelivery.ID.Asc())
	if afterID != "" {
		if aid, err := ids.Lookup(afterID); err == nil {
			q = q.After(whatsappdelivery.Row{ID: aid, CreatedAt: toMillis(afterCreatedAt)})
		}
	}
	rows, err := q.Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := whatsappdelivery.New().TenantIDEq(tid)
	if f.ProviderID != "" {
		pid, err := ids.Lookup(f.ProviderID)
		if err != nil {
			return nil, nil
		}
		q = q.ProviderIDEq(pid)
	}
	if f.MessageID != "" {
		mid, err := ids.Lookup(f.MessageID)
		if err != nil {
			return nil, nil
		}
		q = q.MessageIDEq(mid)
	}
	if len(f.Outcomes) > 0 {
		v := make([]int16, len(f.Outcomes))
		for i, o := range f.Outcomes {
			v[i] = int16(o)
		}
		q = q.OutcomeIn(v...)
	}
	if len(f.Statuses) > 0 {
		v := make([]int16, len(f.Statuses))
		for i, st := range f.Statuses {
			v[i] = int16(st)
		}
		q = q.StatusIn(v...)
	}
	if f.Number != "" {
		q = q.ToNumberHasPrefix(f.Number)
	}
	if !f.From.IsZero() {
		q = q.CreatedAtGte(toMillis(f.From))
	}
	if !f.To.IsZero() {
		q = q.CreatedAtLt(toMillis(f.To))
	}
	q = q.Order(whatsappdelivery.CreatedAt.Desc(), whatsappdelivery.ID.Desc())
	if f.BeforeID != "" {
		if bid, err := ids.Lookup(f.BeforeID); err == nil {
			q = q.After(whatsappdelivery.Row{ID: bid, CreatedAt: toMillis(f.BeforeCreatedAt)})
		}
	}
	rows, err := q.Limit(int64(f.Limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Delivery, len(rows))
	for i, r := range rows {
		out[i] = pgDeliveryFromRow(r)
	}
	return out, nil
}

func (s pgTables) countDeliveries(ctx context.Context, tenantID, providerID string, from, to time.Time) (entities.Counts, error) {
	var c entities.Counts
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return c, nil
	}
	base := whatsappdelivery.New().TenantIDEq(tid)
	if providerID != "" {
		pid, err := ids.Lookup(providerID)
		if err != nil {
			return c, nil
		}
		base = base.ProviderIDEq(pid)
	}
	if !from.IsZero() {
		base = base.CreatedAtGte(toMillis(from))
	}
	if !to.IsZero() {
		base = base.CreatedAtLt(toMillis(to))
	}
	counts := []struct {
		q   whatsappdelivery.Query
		dst *int64
	}{
		{base, &c.Total},
		{base.OutcomeEq(int16(entities.OutcomeQueued)), &c.Queued},
		{base.OutcomeEq(int16(entities.OutcomeRetrying)), &c.Retrying},
		{base.OutcomeEq(int16(entities.OutcomeAccepted)), &c.Accepted},
		{base.OutcomeEq(int16(entities.OutcomeFailed)), &c.Failed},
		{base.StatusEq(int16(entities.StatusSent)), &c.Sent},
		{base.StatusEq(int16(entities.StatusDelivered)), &c.Delivered},
		{base.StatusEq(int16(entities.StatusRead)), &c.Read},
		{base.StatusEq(int16(entities.StatusFailed)), &c.WaFailed},
	}
	for _, k := range counts {
		n, err := k.q.Count(ctx, s.ex)
		if err != nil {
			return c, err
		}
		*k.dst = n
	}
	return c, nil
}

// --- inbox ------------------------------------------------------------------

func pgConversationFromRow(r whatsappconversation.Row) *entities.Conversation {
	return &entities.Conversation{
		ID:             ids.String(r.ID),
		TenantID:       ids.String(r.TenantID),
		ProviderID:     ids.String(r.ProviderID),
		RoomID:         r.RoomID,
		CustomerNumber: r.CustomerNumber,
		CustomerName:   r.CustomerName,
		Cloud:          r.Cloud,
		LastInboundAt:  fromMillis(r.LastInboundAt),
		LastMessageAt:  fromMillis(r.LastMessageAt),
		LastPreview:    r.LastPreview,
		Unread:         int(r.Unread),
		CreatedAt:      fromMillis(r.CreatedAt),
		UpdatedAt:      fromMillis(r.UpdatedAt),
	}
}

func pgChatMessageFromRow(r whatsappchatmessage.Row) *entities.ChatMessage {
	return &entities.ChatMessage{
		ID:             ids.String(r.ID),
		TenantID:       ids.String(r.TenantID),
		ConversationID: ids.String(r.ConversationID),
		QontakID:       r.QontakID,
		Direction:      entities.Direction(r.Direction),
		SenderName:     r.SenderName,
		Type:           r.Type,
		Text:           r.Text,
		MediaURL:       r.MediaURL,
		Status:         entities.Status(r.Status),
		ErrorText:      r.ErrorText,
		CreatedAt:      fromMillis(r.CreatedAt),
		UpdatedAt:      fromMillis(r.UpdatedAt),
	}
}

func (s pgTables) recordMessage(ctx context.Context, in repositories.InboundMessage) (*entities.Conversation, bool, error) {
	tid, err := ids.Parse(in.TenantID)
	if err != nil {
		return nil, false, err
	}
	pid, err := ids.Parse(in.ProviderID)
	if err != nil {
		return nil, false, err
	}
	msg := in.Message
	mid, err := ids.Parse(msg.ID)
	if err != nil {
		return nil, false, err
	}
	at := toMillis(msg.CreatedAt)
	var (
		conv  *entities.Conversation
		added bool
	)
	err = runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		r, ok, err := whatsappconversation.New().ProviderIDEq(pid).RoomIDEq(in.RoomID).One(ctx, ex)
		if err != nil {
			return err
		}
		if !ok {
			cid, err := ids.Parse(in.ConversationID)
			if err != nil {
				return err
			}
			ins := whatsappconversation.Create()
			ins.SetID(cid)
			ins.SetTenantID(tid)
			ins.SetProviderID(pid)
			ins.SetRoomID(in.RoomID)
			ins.SetCustomerNumber(in.CustomerNumber)
			ins.SetCustomerName(in.CustomerName)
			ins.SetCloud(in.Cloud)
			ins.SetLastInboundAt(0)
			ins.SetLastMessageAt(0)
			ins.SetLastPreview("")
			ins.SetUnread(0)
			ins.SetCreatedAt(at)
			ins.SetUpdatedAt(at)
			if _, err := ins.OnConflictProviderIDRoomID().DoNothing().Insert(ctx, ex); err != nil && !errors.Is(err, runtime.ErrConflict) {
				return err
			}
			if r, ok, err = whatsappconversation.New().ProviderIDEq(pid).RoomIDEq(in.RoomID).One(ctx, ex); err != nil {
				return err
			} else if !ok {
				return errors.New("conversation vanished")
			}
		}

		ins := whatsappchatmessage.Create()
		ins.SetID(mid)
		ins.SetTenantID(tid)
		ins.SetConversationID(r.ID)
		ins.SetQontakID(msg.QontakID)
		ins.SetDirection(int16(msg.Direction))
		ins.SetSenderName(msg.SenderName)
		ins.SetType(msg.Type)
		ins.SetText(msg.Text)
		ins.SetMediaURL(msg.MediaURL)
		ins.SetStatus(int16(msg.Status))
		ins.SetErrorText(msg.ErrorText)
		ins.SetCreatedAt(at)
		ins.SetUpdatedAt(at)
		if _, err := ins.OnConflictConversationIDQontakID().DoNothing().Insert(ctx, ex); err != nil {
			if errors.Is(err, runtime.ErrConflict) {
				conv = pgConversationFromRow(r)
				return nil
			}
			return err
		}
		added = true

		m := whatsappconversation.MutateKey(r.ID)
		if at >= r.LastMessageAt {
			m.SetLastMessageAt(at)
			m.SetLastPreview(msg.Preview())
			r.LastMessageAt, r.LastPreview = at, msg.Preview()
		}
		if msg.Direction == entities.DirectionInbound {
			if at > r.LastInboundAt {
				m.SetLastInboundAt(at)
				r.LastInboundAt = at
			}
			m.AddUnread(1)
			r.Unread++
			if in.CustomerName != "" && in.CustomerName != r.CustomerName {
				m.SetCustomerName(in.CustomerName)
				r.CustomerName = in.CustomerName
			}
		}
		m.SetUpdatedAt(at)
		r.UpdatedAt = at
		if _, err := whatsappconversation.New().IDEq(r.ID).UpdateAll(ctx, ex, m); err != nil {
			return err
		}
		conv = pgConversationFromRow(r)
		return nil
	})
	return conv, added, err
}

func (s pgTables) applyChatStatus(ctx context.Context, tenantID, qontakID string, st entities.Status, errorText string, at time.Time) (*entities.ChatMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil || qontakID == "" {
		return nil, nil
	}
	for range 3 {
		r, ok, err := whatsappchatmessage.New().QontakIDEq(qontakID).TenantIDEq(tid).One(ctx, s.ex)
		if err != nil || !ok {
			return nil, err
		}
		cm := pgChatMessageFromRow(r)
		next := cm.Status.Advance(st)
		if next == cm.Status {
			return cm, nil
		}
		m := whatsappchatmessage.MutateKey(r.ID)
		m.SetStatus(int16(next))
		if next == entities.StatusFailed && errorText != "" {
			m.SetErrorText(errorText)
			cm.ErrorText = errorText
		}
		m.SetUpdatedAt(toMillis(at))
		n, err := whatsappchatmessage.New().IDEq(r.ID).StatusEq(r.Status).UpdateAll(ctx, s.ex, m)
		if err != nil {
			return nil, err
		}
		if n == 1 {
			cm.Status = next
			cm.UpdatedAt = at
			return cm, nil
		}
	}
	return nil, errors.New("chat message status kept changing")
}

func (s pgTables) listConversations(ctx context.Context, tenantID, providerID, query string, limit int, before time.Time) ([]*entities.Conversation, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := whatsappconversation.New().TenantIDEq(tid)
	if providerID != "" {
		pid, err := ids.Lookup(providerID)
		if err != nil {
			return nil, nil
		}
		q = q.ProviderIDEq(pid)
	}
	if query != "" {
		q = q.Any(whatsappconversation.CustomerNumber.Contains(query), whatsappconversation.CustomerName.Contains(query))
	}
	if !before.IsZero() {
		q = q.LastMessageAtLt(toMillis(before))
	}
	rows, err := q.Order(whatsappconversation.LastMessageAt.Desc(), whatsappconversation.ID.Desc()).
		Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Conversation, len(rows))
	for i, r := range rows {
		out[i] = pgConversationFromRow(r)
	}
	return out, nil
}

func (s pgTables) searchChatMessages(ctx context.Context, tenantID, providerID, query string, limit int) ([]*entities.ChatMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	var pid *[16]byte
	if providerID != "" {
		p, err := ids.Lookup(providerID)
		if err != nil {
			return nil, nil
		}
		pid = &p
	}
	statement, args := searchChatSQL(tid, pid, query, limit, pgSearchFullText)
	rows, err := pgQueryChat(ctx, s.ex, statement, args)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.ChatMessage, len(rows))
	for i, r := range rows {
		out[i] = pgChatMessageFromRow(r)
	}
	return out, nil
}

func (s pgTables) getConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	cid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := whatsappconversation.New().IDEq(cid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgConversationFromRow(r), nil
}

func (s pgTables) listChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	cid, err := ids.Lookup(conversationID)
	if err != nil {
		return nil, nil
	}
	q := whatsappchatmessage.New().ConversationIDEq(cid).TenantIDEq(tid)
	if !before.IsZero() {
		q = q.CreatedAtLt(toMillis(before))
	}
	rows, err := q.Order(whatsappchatmessage.CreatedAt.Desc(), whatsappchatmessage.ID.Desc()).
		Limit(int64(limit)).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.ChatMessage, len(rows))
	for i, r := range rows {
		out[i] = pgChatMessageFromRow(r)
	}
	return out, nil
}

func (s pgTables) markConversationRead(ctx context.Context, tenantID, id string) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	cid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := whatsappconversation.MutateKey(cid)
	m.SetUnread(0)
	_, err = whatsappconversation.New().IDEq(cid).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// --- retention --------------------------------------------------------------

func (s pgTables) prune(ctx context.Context, before int64) (int64, error) {
	var total int64
	// Anything still queued or retrying is kept, however old: deleting it
	// would drop a message nobody decided not to send.
	n, err := whatsappdelivery.New().CreatedAtLt(before).
		OutcomeNotIn(int16(entities.OutcomeQueued), int16(entities.OutcomeRetrying)).
		DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	if _, err := s.ex.Exec(ctx, pruneMessagesSQL, []any{before}); err != nil {
		return total, err
	}
	n, err = whatsappchatmessage.New().CreatedAtLt(before).DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	n, err = whatsappconversation.New().LastMessageAtLt(before).DeleteAll(ctx, s.ex)
	total += n
	return total, err
}
