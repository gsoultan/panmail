package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/telegrambot"
	"github.com/gsoultan/panmail/internal/storage/pg/telegramchatmessage"
	"github.com/gsoultan/panmail/internal/storage/pg/telegramconversation"
	"github.com/gsoultan/panmail/internal/storage/pg/telegramdelivery"
	"github.com/gsoultan/panmail/internal/storage/pg/telegrammedia"
	"github.com/gsoultan/panmail/internal/storage/pg/telegrammessage"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgTables is the Telegram tables on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgTables struct {
	ex runtime.DB
}

// --- bots -------------------------------------------------------------------

func pgBotFromRow(r telegrambot.Row) *entities.Bot {
	return &entities.Bot{
		ID:                      ids.String(r.ID),
		TenantID:                ids.String(r.TenantID),
		Name:                    r.Name,
		Token:                   r.Credentials,
		TelegramID:              r.TelegramID,
		Username:                r.Username,
		FirstName:               r.FirstName,
		CanJoinGroups:           r.CanJoinGroups,
		CanReadAllGroupMessages: r.CanReadAllGroupMessages,
		RateLimitPerSecond:      int(r.RateLimitPerSecond),
		WebhookSecretHash:       r.WebhookSecretHash,
		WebhookBaseURL:          r.WebhookBaseURL,
		WebhookConnectedAt:      fromMillis(r.WebhookConnectedAt),
		Health:                  entities.Health(r.Health),
		HealthSince:             fromMillis(r.HealthSince),
		HealthNote:              r.HealthNote,
		CreatedAt:               fromMillis(r.CreatedAt),
		UpdatedAt:               fromMillis(r.UpdatedAt),
	}
}

func (s pgTables) listBots(ctx context.Context, tenantID string) ([]*entities.Bot, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := telegrambot.New().TenantIDEq(tid).Order(telegrambot.Name.Asc()).Limit(maxBots).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Bot, len(rows))
	for i, r := range rows {
		out[i] = pgBotFromRow(r)
	}
	return out, nil
}

func (s pgTables) getBot(ctx context.Context, tenantID, id string) (*entities.Bot, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	bid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := telegrambot.New().IDEq(bid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgBotFromRow(r), nil
}

func (s pgTables) botByID(ctx context.Context, id string) (*entities.Bot, error) {
	bid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := telegrambot.New().IDEq(bid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgBotFromRow(r), nil
}

func (s pgTables) createBot(ctx context.Context, b *entities.Bot, sealed string) error {
	id, err := ids.Parse(b.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(b.TenantID)
	if err != nil {
		return err
	}
	ins := telegrambot.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(b.Name)
	ins.SetCredentials(sealed)
	ins.SetTelegramID(b.TelegramID)
	ins.SetUsername(b.Username)
	ins.SetFirstName(b.FirstName)
	ins.SetCanJoinGroups(b.CanJoinGroups)
	ins.SetCanReadAllGroupMessages(b.CanReadAllGroupMessages)
	ins.SetRateLimitPerSecond(int32(b.RateLimitPerSecond))
	ins.SetWebhookSecretHash("")
	ins.SetWebhookBaseURL("")
	ins.SetWebhookConnectedAt(0)
	ins.SetHealth(int16(entities.HealthHealthy))
	ins.SetHealthSince(toMillis(b.CreatedAt))
	ins.SetHealthNote("")
	ins.SetCreatedAt(toMillis(b.CreatedAt))
	ins.SetUpdatedAt(toMillis(b.UpdatedAt))
	if _, err := ins.OnConflictTenantIDName().DoNothing().Insert(ctx, s.ex); err != nil {
		if errors.Is(err, runtime.ErrConflict) {
			return repositories.ErrBotNameTaken
		}
		return err
	}
	return nil
}

func (s pgTables) updateBot(ctx context.Context, b *entities.Bot, sealed string) error {
	id, err := ids.Lookup(b.ID)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(b.TenantID)
	if err != nil {
		return nil
	}
	taken, err := telegrambot.New().TenantIDEq(tid).NameEq(b.Name).IDNotEq(id).Exists(ctx, s.ex)
	if err != nil {
		return err
	}
	if taken {
		return repositories.ErrBotNameTaken
	}
	m := telegrambot.MutateKey(id)
	m.SetName(b.Name)
	if sealed != "" {
		m.SetCredentials(sealed)
	}
	m.SetTelegramID(b.TelegramID)
	m.SetUsername(b.Username)
	m.SetFirstName(b.FirstName)
	m.SetCanJoinGroups(b.CanJoinGroups)
	m.SetCanReadAllGroupMessages(b.CanReadAllGroupMessages)
	m.SetRateLimitPerSecond(int32(b.RateLimitPerSecond))
	m.SetUpdatedAt(toMillis(b.UpdatedAt))
	_, err = telegrambot.New().IDEq(id).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// deleteBot removes the bot with its media and inbox (chat messages go
// first, then their conversations). Sends stay for the report.
func (s pgTables) deleteBot(ctx context.Context, tenantID, id string) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	bid, err := ids.Lookup(id)
	if err != nil {
		return false, nil
	}
	deleted := false
	err = runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		n, err := telegrambot.New().IDEq(bid).TenantIDEq(tid).DeleteAll(ctx, ex)
		if err != nil || n == 0 {
			return err
		}
		deleted = true
		if _, err := telegrammedia.New().BotIDEq(bid).TenantIDEq(tid).DeleteAll(ctx, ex); err != nil {
			return err
		}
		if _, err := telegramchatmessage.New().BotIDEq(bid).TenantIDEq(tid).DeleteAll(ctx, ex); err != nil {
			return err
		}
		_, err = telegramconversation.New().BotIDEq(bid).TenantIDEq(tid).DeleteAll(ctx, ex)
		return err
	})
	return deleted, err
}

func (s pgTables) setBotHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	bid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := telegrambot.MutateKey(bid)
	m.SetHealth(int16(h))
	m.SetHealthSince(toMillis(since))
	m.SetHealthNote(note)
	_, err = telegrambot.New().IDEq(bid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) setWebhook(ctx context.Context, tenantID, id, hash, baseURL string, at time.Time) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	bid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := telegrambot.MutateKey(bid)
	m.SetWebhookSecretHash(hash)
	m.SetWebhookBaseURL(baseURL)
	m.SetWebhookConnectedAt(toMillis(at))
	_, err = telegrambot.New().IDEq(bid).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// rotateBots passes every stored token to reseal and writes back the ones
// it changes.
func (s pgTables) rotateBots(ctx context.Context, reseal resealFunc) (int, error) {
	rotated := 0
	q := telegrambot.New().Order(telegrambot.ID.Asc()).Limit(rotateBatch)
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
			m := telegrambot.MutateKey(r.ID)
			m.SetCredentials(sealed)
			if _, err := telegrambot.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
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

// --- media ------------------------------------------------------------------

func (s pgTables) createMedia(ctx context.Context, m *entities.Media) error {
	id, err := ids.Parse(m.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	bid, err := ids.Parse(m.BotID)
	if err != nil {
		return err
	}
	ins := telegrammedia.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetBotID(bid)
	ins.SetFileName(m.FileName)
	ins.SetContentType(m.ContentType)
	ins.SetSize(m.Size)
	ins.SetContent(m.Content)
	ins.SetFileID("")
	ins.SetCreatedAt(toMillis(m.CreatedAt))
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgTables) getMedia(ctx context.Context, tenantID, id string, withContent bool) (*entities.Media, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := telegrammedia.New().IDEq(mid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	m := &entities.Media{
		ID: ids.String(r.ID), TenantID: ids.String(r.TenantID), BotID: ids.String(r.BotID),
		FileName: r.FileName, ContentType: r.ContentType, Size: r.Size, FileID: r.FileID,
		CreatedAt: fromMillis(r.CreatedAt),
	}
	if withContent {
		m.Content = r.Content
	}
	return m, nil
}

func (s pgTables) setMediaFileID(ctx context.Context, id, fileID string) error {
	mid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := telegrammedia.MutateKey(mid)
	m.SetFileID(fileID)
	_, err = telegrammedia.New().IDEq(mid).UpdateAll(ctx, s.ex, m)
	return err
}

// --- sends and deliveries ---------------------------------------------------

func pgMessageFromRow(r telegrammessage.Row) *entities.Message {
	m := &entities.Message{
		ID:             ids.String(r.ID),
		TenantID:       ids.String(r.TenantID),
		BotID:          ids.String(r.BotID),
		IdempotencyKey: r.IdempotencyKey,
		RequestHash:    r.RequestHash,
		Name:           r.Name,
		FileName:       r.FileName,
		FileID:         r.FileID,
		Recipients:     int(r.Recipients),
		CreatedAt:      fromMillis(r.CreatedAt),
		UpdatedAt:      fromMillis(r.UpdatedAt),
	}
	_ = json.Unmarshal([]byte(r.Content), &m.Content)
	if r.MediaID != "" {
		m.Content.MediaID = r.MediaID
	}
	if r.Metadata != "" {
		_ = json.Unmarshal([]byte(r.Metadata), &m.Metadata)
	}
	return m
}

func pgDeliveryFromRow(r telegramdelivery.Row) *entities.Delivery {
	return &entities.Delivery{
		ID:                ids.String(r.ID),
		TenantID:          ids.String(r.TenantID),
		MessageID:         ids.String(r.MessageID),
		BotID:             ids.String(r.BotID),
		ChatID:            r.ChatID,
		ChatName:          r.ChatName,
		Outcome:           entities.Outcome(r.Outcome),
		Failure:           entities.Failure(r.Failure),
		Attempts:          int(r.Attempts),
		NextAttemptAt:     fromMillis(r.NextAttemptAt),
		ClaimToken:        r.ClaimToken,
		SendingAt:         fromMillis(r.SendingAt),
		TelegramMessageID: r.TelegramMessageID,
		HTTPStatus:        int(r.HttpStatus),
		ErrorText:         r.ErrorText,
		SentAt:            fromMillis(r.SentAt),
		CreatedAt:         fromMillis(r.CreatedAt),
		UpdatedAt:         fromMillis(r.UpdatedAt),
	}
}

func pgDeliveryRow(d *entities.Delivery) (telegramdelivery.Row, error) {
	id, err := ids.Parse(d.ID)
	if err != nil {
		return telegramdelivery.Row{}, err
	}
	tid, err := ids.Parse(d.TenantID)
	if err != nil {
		return telegramdelivery.Row{}, err
	}
	mid, err := ids.Parse(d.MessageID)
	if err != nil {
		return telegramdelivery.Row{}, err
	}
	bid, err := ids.Parse(d.BotID)
	if err != nil {
		return telegramdelivery.Row{}, err
	}
	return telegramdelivery.Row{
		ID:                id,
		TenantID:          tid,
		MessageID:         mid,
		BotID:             bid,
		ChatID:            d.ChatID,
		ChatName:          d.ChatName,
		Outcome:           int16(d.Outcome),
		Failure:           int16(d.Failure),
		Attempts:          int32(d.Attempts),
		NextAttemptAt:     toMillis(d.NextAttemptAt),
		TelegramMessageID: d.TelegramMessageID,
		HttpStatus:        int16(d.HTTPStatus),
		ErrorText:         d.ErrorText,
		SentAt:            toMillis(d.SentAt),
		CreatedAt:         toMillis(d.CreatedAt),
		UpdatedAt:         toMillis(d.UpdatedAt),
	}, nil
}

func (s pgTables) createMessage(ctx context.Context, m *entities.Message, content string, ds []*entities.Delivery) error {
	id, err := ids.Parse(m.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	bid, err := ids.Parse(m.BotID)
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
		ops = append(ops, telegramdelivery.InsertOp(row))
	}

	return runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		ins := telegrammessage.Create()
		ins.SetID(id)
		ins.SetTenantID(tid)
		ins.SetBotID(bid)
		ins.SetIdempotencyKey(m.IdempotencyKey)
		ins.SetRequestHash(m.RequestHash)
		ins.SetName(m.Name)
		ins.SetContent(content)
		ins.SetMediaID(m.Content.MediaID)
		ins.SetFileName(m.FileName)
		ins.SetFileID(m.FileID)
		ins.SetRecipients(int32(m.Recipients))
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
	r, ok, err := telegrammessage.New().TenantIDEq(tid).IdempotencyKeyEq(key).One(ctx, s.ex)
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
	r, ok, err := telegrammessage.New().IDEq(mid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

func (s pgTables) setMessageFileID(ctx context.Context, id, fileID string) error {
	mid, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := telegrammessage.MutateKey(mid)
	m.SetFileID(fileID)
	_, err = telegrammessage.New().IDEq(mid).FileIDEq("").UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) listMessages(ctx context.Context, tenantID, botID string, limit int, before time.Time) ([]*entities.Message, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := telegrammessage.New().TenantIDEq(tid)
	if botID != "" {
		bid, err := ids.Lookup(botID)
		if err != nil {
			return nil, nil
		}
		q = q.BotIDEq(bid)
	}
	if !before.IsZero() {
		q = q.CreatedAtLt(toMillis(before))
	}
	rows, err := q.Order(telegrammessage.CreatedAt.Desc(), telegrammessage.ID.Desc()).Limit(int64(limit)).List(ctx, s.ex)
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
	rows, err := telegramdelivery.New().MessageIDEq(mid).TenantIDEq(tid).
		Order(telegramdelivery.CreatedAt.Asc(), telegramdelivery.ID.Asc()).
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
	rows, err := telegramdelivery.New().ClaimTokenEq(token).
		Order(telegramdelivery.NextAttemptAt.Asc()).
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

// begin renews a claim and marks the call under way.
func (s pgTables) begin(ctx context.Context, d *entities.Delivery, now int64) (bool, error) {
	id, err := ids.Lookup(d.ID)
	if err != nil {
		return false, nil
	}
	m := telegramdelivery.MutateKey(id)
	m.SetClaimedAt(now)
	m.SetSendingAt(now)
	n, err := telegramdelivery.New().IDEq(id).ClaimTokenEq(d.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

func (s pgTables) finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	id, err := ids.Lookup(d.ID)
	if err != nil {
		return false, nil
	}
	m := telegramdelivery.MutateKey(id)
	m.SetChatID(d.ChatID)
	m.SetOutcome(int16(d.Outcome))
	m.SetFailure(int16(d.Failure))
	m.SetAttempts(int32(d.Attempts))
	m.SetNextAttemptAt(toMillis(d.NextAttemptAt))
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetSendingAt(0)
	m.SetTelegramMessageID(d.TelegramMessageID)
	m.SetHttpStatus(int16(d.HTTPStatus))
	m.SetErrorText(d.ErrorText)
	m.SetSentAt(toMillis(d.SentAt))
	m.SetUpdatedAt(toMillis(d.UpdatedAt))
	n, err := telegramdelivery.New().IDEq(id).ClaimTokenEq(d.ClaimToken).UpdateAll(ctx, s.ex, m)
	return n == 1, err
}

// requeue queues failed deliveries again.
func (s pgTables) requeue(ctx context.Context, tenantID string, idList []string, now int64) (int, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	keys := ids.ParseAll(idList)
	if len(keys) == 0 {
		return 0, nil
	}
	m := telegramdelivery.Mutate(telegramdelivery.Row{})
	m.SetOutcome(int16(entities.OutcomeQueued))
	m.SetFailure(int16(entities.FailureNone))
	m.SetAttempts(0)
	m.SetNextAttemptAt(now)
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetSendingAt(0)
	m.SetUpdatedAt(now)
	n, err := telegramdelivery.New().TenantIDEq(tid).IDIn(keys...).
		OutcomeEq(int16(entities.OutcomeFailed)).
		UpdateAll(ctx, s.ex, m)
	return int(n), err
}

func (s pgTables) listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := telegramdelivery.New().TenantIDEq(tid)
	if f.BotID != "" {
		bid, err := ids.Lookup(f.BotID)
		if err != nil {
			return nil, nil
		}
		q = q.BotIDEq(bid)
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
	if len(f.Failures) > 0 {
		v := make([]int16, len(f.Failures))
		for i, fl := range f.Failures {
			v[i] = int16(fl)
		}
		q = q.FailureIn(v...)
	}
	if f.ChatID != "" {
		q = q.ChatIDEq(f.ChatID)
	}
	if !f.From.IsZero() {
		q = q.CreatedAtGte(toMillis(f.From))
	}
	if !f.To.IsZero() {
		q = q.CreatedAtLt(toMillis(f.To))
	}
	q = q.Order(telegramdelivery.CreatedAt.Desc(), telegramdelivery.ID.Desc())
	if f.BeforeID != "" {
		if bid, err := ids.Lookup(f.BeforeID); err == nil {
			q = q.After(telegramdelivery.Row{ID: bid, CreatedAt: toMillis(f.BeforeCreatedAt)})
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

func (s pgTables) countDeliveries(ctx context.Context, tenantID, botID string, from, to time.Time) (entities.Counts, error) {
	var c entities.Counts
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return c, nil
	}
	base := telegramdelivery.New().TenantIDEq(tid)
	in := telegramchatmessage.New().TenantIDEq(tid).DirectionEq(int16(entities.DirectionInbound))
	if botID != "" {
		bid, err := ids.Lookup(botID)
		if err != nil {
			return c, nil
		}
		base = base.BotIDEq(bid)
		in = in.BotIDEq(bid)
	}
	if !from.IsZero() {
		base = base.CreatedAtGte(toMillis(from))
		in = in.CreatedAtGte(toMillis(from))
	}
	if !to.IsZero() {
		base = base.CreatedAtLt(toMillis(to))
		in = in.CreatedAtLt(toMillis(to))
	}
	counts := []struct {
		q   telegramdelivery.Query
		dst *int64
	}{
		{base, &c.Total},
		{base.OutcomeEq(int16(entities.OutcomeQueued)), &c.Queued},
		{base.OutcomeEq(int16(entities.OutcomeRetrying)), &c.Retrying},
		{base.OutcomeEq(int16(entities.OutcomeSent)), &c.Sent},
		{base.OutcomeEq(int16(entities.OutcomeFailed)), &c.Failed},
		{base.OutcomeEq(int16(entities.OutcomeFailed)).FailureEq(int16(entities.FailureBlocked)), &c.Blocked},
	}
	for _, k := range counts {
		n, err := k.q.Count(ctx, s.ex)
		if err != nil {
			return c, err
		}
		*k.dst = n
	}
	n, err := in.Count(ctx, s.ex)
	if err != nil {
		return c, err
	}
	c.Received = n
	return c, nil
}

// --- inbox ------------------------------------------------------------------

func pgConversationFromRow(r telegramconversation.Row) *entities.Conversation {
	return &entities.Conversation{
		ID:            ids.String(r.ID),
		TenantID:      ids.String(r.TenantID),
		BotID:         ids.String(r.BotID),
		ChatID:        r.ChatID,
		ChatType:      r.ChatType,
		Title:         r.Title,
		Username:      r.Username,
		MemberStatus:  r.MemberStatus,
		LastInboundAt: fromMillis(r.LastInboundAt),
		LastMessageAt: fromMillis(r.LastMessageAt),
		LastPreview:   r.LastPreview,
		Unread:        int(r.Unread),
		CreatedAt:     fromMillis(r.CreatedAt),
		UpdatedAt:     fromMillis(r.UpdatedAt),
	}
}

func pgChatMessageFromRow(r telegramchatmessage.Row) *entities.ChatMessage {
	return &entities.ChatMessage{
		ID:                ids.String(r.ID),
		TenantID:          ids.String(r.TenantID),
		ConversationID:    ids.String(r.ConversationID),
		ExternalID:        r.ExternalID,
		TelegramMessageID: r.TelegramMessageID,
		Direction:         entities.Direction(r.Direction),
		SenderName:        r.SenderName,
		SenderUsername:    r.SenderUsername,
		Type:              r.Type,
		Text:              r.Text,
		FileID:            r.FileID,
		FileName:          r.FileName,
		MimeType:          r.MimeType,
		FileSize:          r.FileSize,
		ReplyToMessageID:  r.ReplyToMessageID,
		Edited:            r.Edited,
		DeliveryID:        r.DeliveryID,
		Outcome:           entities.Outcome(r.Outcome),
		ErrorText:         r.ErrorText,
		CreatedAt:         fromMillis(r.CreatedAt),
		UpdatedAt:         fromMillis(r.UpdatedAt),
	}
}

// pgEnsureConversation finds the chat's conversation, creating it if need
// be, and brings its title, username and type up to date. created says
// whether it is new.
func pgEnsureConversation(ctx context.Context, ex runtime.Executor, chat repositories.ChatInfo, at int64) (telegramconversation.Row, bool, error) {
	tid, err := ids.Parse(chat.TenantID)
	if err != nil {
		return telegramconversation.Row{}, false, err
	}
	bid, err := ids.Parse(chat.BotID)
	if err != nil {
		return telegramconversation.Row{}, false, err
	}
	r, ok, err := telegramconversation.New().BotIDEq(bid).ChatIDEq(chat.ChatID).One(ctx, ex)
	if err != nil {
		return r, false, err
	}
	created := false
	if !ok {
		cid, err := ids.Parse(chat.ConversationID)
		if err != nil {
			return r, false, err
		}
		ins := telegramconversation.Create()
		ins.SetID(cid)
		ins.SetTenantID(tid)
		ins.SetBotID(bid)
		ins.SetChatID(chat.ChatID)
		ins.SetChatType(chat.ChatType)
		ins.SetTitle(chat.Title)
		ins.SetUsername(chat.Username)
		ins.SetMemberStatus("")
		ins.SetLastInboundAt(0)
		ins.SetLastMessageAt(at)
		ins.SetLastPreview("")
		ins.SetUnread(0)
		ins.SetCreatedAt(at)
		ins.SetUpdatedAt(at)
		if _, err := ins.OnConflictBotIDChatID().DoNothing().Insert(ctx, ex); err != nil && !errors.Is(err, runtime.ErrConflict) {
			return r, false, err
		} else if err == nil {
			created = true
		}
		if r, ok, err = telegramconversation.New().BotIDEq(bid).ChatIDEq(chat.ChatID).One(ctx, ex); err != nil {
			return r, false, err
		} else if !ok {
			return r, false, errors.New("conversation vanished")
		}
		return r, created, nil
	}
	m := telegramconversation.MutateKey(r.ID)
	changed := false
	if chat.Title != "" && chat.Title != r.Title {
		m.SetTitle(chat.Title)
		r.Title, changed = chat.Title, true
	}
	if chat.Username != "" && chat.Username != r.Username {
		m.SetUsername(chat.Username)
		r.Username, changed = chat.Username, true
	}
	if chat.ChatType != "" && chat.ChatType != r.ChatType {
		m.SetChatType(chat.ChatType)
		r.ChatType, changed = chat.ChatType, true
	}
	if changed {
		if _, err := telegramconversation.New().IDEq(r.ID).UpdateAll(ctx, ex, m); err != nil {
			return r, false, err
		}
	}
	return r, false, nil
}

func (s pgTables) recordMessage(ctx context.Context, chat repositories.ChatInfo, msg *entities.ChatMessage) (*entities.Conversation, bool, error) {
	tid, err := ids.Parse(chat.TenantID)
	if err != nil {
		return nil, false, err
	}
	bid, err := ids.Parse(chat.BotID)
	if err != nil {
		return nil, false, err
	}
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
		r, _, err := pgEnsureConversation(ctx, ex, chat, at)
		if err != nil {
			return err
		}
		ins := telegramchatmessage.Create()
		ins.SetID(mid)
		ins.SetTenantID(tid)
		ins.SetConversationID(r.ID)
		ins.SetBotID(bid)
		ins.SetExternalID(msg.ExternalID)
		ins.SetTelegramMessageID(msg.TelegramMessageID)
		ins.SetDirection(int16(msg.Direction))
		ins.SetSenderName(msg.SenderName)
		ins.SetSenderUsername(msg.SenderUsername)
		ins.SetType(msg.Type)
		ins.SetText(msg.Text)
		ins.SetFileID(msg.FileID)
		ins.SetFileName(msg.FileName)
		ins.SetMimeType(msg.MimeType)
		ins.SetFileSize(msg.FileSize)
		ins.SetReplyToMessageID(msg.ReplyToMessageID)
		ins.SetEdited(msg.Edited)
		ins.SetDeliveryID(msg.DeliveryID)
		ins.SetOutcome(int16(msg.Outcome))
		ins.SetErrorText(msg.ErrorText)
		ins.SetCreatedAt(at)
		ins.SetUpdatedAt(at)
		if _, err := ins.OnConflictConversationIDExternalID().DoNothing().Insert(ctx, ex); err != nil {
			if errors.Is(err, runtime.ErrConflict) {
				conv = pgConversationFromRow(r)
				return nil
			}
			return err
		}
		added = true
		msg.ConversationID = ids.String(r.ID)

		m := telegramconversation.MutateKey(r.ID)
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
		}
		m.SetUpdatedAt(at)
		r.UpdatedAt = at
		if _, err := telegramconversation.New().IDEq(r.ID).UpdateAll(ctx, ex, m); err != nil {
			return err
		}
		conv = pgConversationFromRow(r)
		return nil
	})
	return conv, added, err
}

func (s pgTables) editMessage(ctx context.Context, e repositories.Edit) (*entities.ChatMessage, error) {
	bid, err := ids.Lookup(e.BotID)
	if err != nil {
		return nil, nil
	}
	tid, err := ids.Lookup(e.TenantID)
	if err != nil {
		return nil, nil
	}
	c, ok, err := telegramconversation.New().BotIDEq(bid).ChatIDEq(e.ChatID).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	r, ok, err := telegramchatmessage.New().ConversationIDEq(c.ID).ExternalIDEq(e.ExternalID).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	// Telegram delivers an update again when the last answer was lost, and
	// can deliver an older edit after a newer one. Neither is a change.
	if r.Edited && (r.UpdatedAt >= toMillis(e.At) || r.Text == e.Text) {
		return nil, nil
	}
	m := telegramchatmessage.MutateKey(r.ID)
	m.SetText(e.Text)
	m.SetEdited(true)
	m.SetUpdatedAt(toMillis(e.At))
	if _, err := telegramchatmessage.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
		return nil, err
	}
	cm := pgChatMessageFromRow(r)
	cm.Text, cm.Edited, cm.UpdatedAt = e.Text, true, e.At
	return cm, nil
}

func (s pgTables) setMemberStatus(ctx context.Context, chat repositories.ChatInfo, status string, at time.Time) (*entities.Conversation, *entities.Conversation, error) {
	var before, after *entities.Conversation
	ms := toMillis(at)
	err := runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		r, created, err := pgEnsureConversation(ctx, ex, chat, ms)
		if err != nil {
			return err
		}
		if !created {
			before = pgConversationFromRow(r)
		}
		if r.MemberStatus != status {
			m := telegramconversation.MutateKey(r.ID)
			m.SetMemberStatus(status)
			m.SetUpdatedAt(ms)
			if _, err := telegramconversation.New().IDEq(r.ID).UpdateAll(ctx, ex, m); err != nil {
				return err
			}
			r.MemberStatus, r.UpdatedAt = status, ms
		}
		after = pgConversationFromRow(r)
		return nil
	})
	return before, after, err
}

// moveChat renames a group's conversation to its supergroup's id, unless
// the supergroup has one already.
func (s pgTables) moveChat(ctx context.Context, botID, from, to string) error {
	bid, err := ids.Lookup(botID)
	if err != nil {
		return nil
	}
	taken, err := telegramconversation.New().BotIDEq(bid).ChatIDEq(to).Exists(ctx, s.ex)
	if err != nil || taken {
		return err
	}
	m := telegramconversation.Mutate(telegramconversation.Row{})
	m.SetChatID(to)
	m.SetChatType("supergroup")
	_, err = telegramconversation.New().BotIDEq(bid).ChatIDEq(from).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgTables) listConversations(ctx context.Context, tenantID, botID, query string, limit int, before time.Time) ([]*entities.Conversation, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	q := telegramconversation.New().TenantIDEq(tid)
	if botID != "" {
		bid, err := ids.Lookup(botID)
		if err != nil {
			return nil, nil
		}
		q = q.BotIDEq(bid)
	}
	if query != "" {
		pat := likeContains(query)
		q = q.Any(telegramconversation.Title.ILike(pat), telegramconversation.Username.ILike(pat),
			telegramconversation.ChatID.ILike(pat))
	}
	if !before.IsZero() {
		q = q.LastMessageAtLt(toMillis(before))
	}
	rows, err := q.Order(telegramconversation.LastMessageAt.Desc(), telegramconversation.ID.Desc()).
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

func (s pgTables) searchChatMessages(ctx context.Context, tenantID, botID, conversationID, query string, limit int, before time.Time) ([]*entities.ChatMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	scope := searchScope{before: toMillis(before)}
	if botID != "" {
		b, err := ids.Lookup(botID)
		if err != nil {
			return nil, nil
		}
		scope.bot = &b
	}
	if conversationID != "" {
		c, err := ids.Lookup(conversationID)
		if err != nil {
			return nil, nil
		}
		scope.conversation = &c
	}
	statement, args := searchChatSQL(tid, scope, query, limit, pgSearchFullText)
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
	r, ok, err := telegramconversation.New().IDEq(cid).TenantIDEq(tid).One(ctx, s.ex)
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
	q := telegramchatmessage.New().ConversationIDEq(cid).TenantIDEq(tid)
	if !before.IsZero() {
		q = q.CreatedAtLt(toMillis(before))
	}
	rows, err := q.Order(telegramchatmessage.CreatedAt.Desc(), telegramchatmessage.ID.Desc()).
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

func (s pgTables) getChatMessage(ctx context.Context, tenantID, id string) (*entities.ChatMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := telegramchatmessage.New().IDEq(mid).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgChatMessageFromRow(r), nil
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
	m := telegramconversation.MutateKey(cid)
	m.SetUnread(0)
	_, err = telegramconversation.New().IDEq(cid).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

// --- retention --------------------------------------------------------------

func (s pgTables) prune(ctx context.Context, before, mediaBefore int64) (int64, error) {
	var total int64
	// Anything still queued or retrying is kept, however old: deleting it
	// would drop a message nobody decided not to send.
	n, err := telegramdelivery.New().CreatedAtLt(before).
		OutcomeNotIn(int16(entities.OutcomeQueued), int16(entities.OutcomeRetrying)).
		DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	if _, err := s.ex.Exec(ctx, pruneMessagesSQL, []any{before}); err != nil {
		return total, err
	}
	n, err = telegramchatmessage.New().CreatedAtLt(before).DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	n, err = telegramconversation.New().LastMessageAtLt(before).DeleteAll(ctx, s.ex)
	total += n
	if err != nil {
		return total, err
	}
	n, err = telegrammedia.New().CreatedAtLt(mediaBefore).DeleteAll(ctx, s.ex)
	total += n
	return total, err
}
