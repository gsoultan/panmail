package postgres

import (
	"context"
	"time"

	"github.com/gsoultan/panmail/internal/sent_copy/entities"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/sentcopyjob"
	"github.com/gsoultan/panmail/internal/storage/pg/sentcopymailbox"
	"github.com/gsoultan/panmail/internal/storage/pg/sentcopysetting"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgTables is the Sent copies tables on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgTables struct {
	ex runtime.DB
}

// pgRotateBatch is how many rows one rotation read holds at a time.
const pgRotateBatch = 500

func (s pgTables) getSettings(ctx context.Context, tenantID string) (*entities.Settings, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := sentcopysetting.New().TenantIDEq(tid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return &entities.Settings{
		TenantID:        tenantID,
		Mode:            entities.Mode(r.Mode),
		IMAPHost:        r.ImapHost,
		IMAPPort:        int(r.ImapPort),
		IMAPUseSSL:      r.ImapUseSsl,
		SentFolder:      r.SentFolder,
		MasterUsername:  r.MasterUsername,
		MasterPassword:  r.MasterPassword,
		MasterSeparator: r.MasterSeparator,
		UpdatedAt:       r.UpdatedAt,
	}, nil
}

func (s pgTables) saveSettings(ctx context.Context, set *entities.Settings, sealed string) error {
	tid, err := ids.Parse(set.TenantID)
	if err != nil {
		return err
	}
	ins := sentcopysetting.Create()
	ins.SetTenantID(tid)
	ins.SetMode(string(set.Mode))
	ins.SetImapHost(set.IMAPHost)
	ins.SetImapPort(int32(set.IMAPPort))
	ins.SetImapUseSsl(set.IMAPUseSSL)
	ins.SetSentFolder(set.SentFolder)
	ins.SetMasterUsername(set.MasterUsername)
	ins.SetMasterPassword(sealed)
	ins.SetMasterSeparator(set.MasterSeparator)
	ins.SetCreatedAt(set.UpdatedAt.UTC())
	ins.SetUpdatedAt(set.UpdatedAt.UTC())
	_, err = ins.OnConflictTenantID().Insert(ctx, s.ex)
	return err
}

func (s pgTables) listMailboxes(ctx context.Context, tenantID string) ([]*entities.Mailbox, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := sentcopymailbox.New().
		TenantIDEq(tid).
		Order(sentcopymailbox.Address.Asc()).
		Limit(maxMailboxesPerTenant).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	out := make([]*entities.Mailbox, len(rows))
	for i, r := range rows {
		out[i] = pgMailboxFromRow(tenantID, r)
	}
	return out, nil
}

func (s pgTables) getMailbox(ctx context.Context, tenantID, address string) (*entities.Mailbox, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := sentcopymailbox.New().TenantIDEq(tid).AddressEq(address).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMailboxFromRow(tenantID, r), nil
}

func (s pgTables) saveMailbox(ctx context.Context, m *entities.Mailbox, sealed string) error {
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	ins := sentcopymailbox.Create()
	ins.SetTenantID(tid)
	ins.SetAddress(m.Address)
	ins.SetUsername(m.Username)
	ins.SetPassword(sealed)
	ins.SetCreatedAt(m.UpdatedAt.UTC())
	ins.SetUpdatedAt(m.UpdatedAt.UTC())
	_, err = ins.OnConflictTenantIDAddress().Insert(ctx, s.ex)
	return err
}

func (s pgTables) deleteMailbox(ctx context.Context, tenantID, address string) (bool, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return false, nil
	}
	n, err := sentcopymailbox.New().TenantIDEq(tid).AddressEq(address).DeleteAll(ctx, s.ex)
	return n > 0, err
}

func (s pgTables) enqueueJob(ctx context.Context, job *entities.Job, now int64) error {
	id, err := ids.Parse(job.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(job.TenantID)
	if err != nil {
		return err
	}
	mid, err := ids.Parse(job.MessageID)
	if err != nil {
		return err
	}
	ins := sentcopyjob.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetMessageID(mid)
	ins.SetRequest(runtime.JSON(job.Request))
	ins.SetAttempts(0)
	ins.SetNextAttemptAt(now)
	ins.SetCreatedAt(now)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// claimJobs reads the due candidates, then claims each with a compare-and-set
// on the token it was read with: of two instances that read the same job,
// one moves the token and the other's update matches nothing.
func (s pgTables) claimJobs(ctx context.Context, now, staleBefore int64, limit int) ([]*entities.Job, error) {
	candidates, err := sentcopyjob.New().
		NextAttemptAtLte(now).
		AnyOf(
			sentcopyjob.And(sentcopyjob.ClaimToken.Eq("")),
			sentcopyjob.And(sentcopyjob.ClaimedAt.Lt(staleBefore)),
		).
		Order(sentcopyjob.NextAttemptAt.Asc()).
		Limit(int64(max(limit, 0))).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}

	var claimed []*entities.Job
	for _, c := range candidates {
		token, err := newToken()
		if err != nil {
			return claimed, err
		}
		m := sentcopyjob.MutateKey(c.ID)
		m.SetClaimToken(token)
		m.SetClaimedAt(now)
		n, err := sentcopyjob.New().IDEq(c.ID).ClaimTokenEq(c.ClaimToken).UpdateAll(ctx, s.ex, m)
		if err != nil {
			return claimed, err
		}
		if n != 1 {
			continue
		}

		r, ok, err := sentcopyjob.New().IDEq(c.ID).One(ctx, s.ex)
		if err != nil {
			return claimed, err
		}
		if !ok {
			continue
		}
		claimed = append(claimed, &entities.Job{
			ID:         ids.String(r.ID),
			TenantID:   ids.String(r.TenantID),
			MessageID:  ids.String(r.MessageID),
			Request:    []byte(r.Request),
			Attempts:   int(r.Attempts),
			ClaimToken: r.ClaimToken,
			LastError:  r.LastError,
			CreatedAt:  time.Unix(r.CreatedAt, 0),
		})
	}
	return claimed, nil
}

func (s pgTables) completeJob(ctx context.Context, id, claimToken string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = sentcopyjob.New().IDEq(key).ClaimTokenEq(claimToken).DeleteAll(ctx, s.ex)
	return err
}

func (s pgTables) rescheduleJob(ctx context.Context, id, claimToken string, attempts int, next int64, lastError string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	m := sentcopyjob.MutateKey(key)
	m.SetClaimToken("")
	m.SetClaimedAt(0)
	m.SetAttempts(int32(attempts))
	m.SetNextAttemptAt(next)
	m.SetLastError(lastError)
	_, err = sentcopyjob.New().IDEq(key).ClaimTokenEq(claimToken).UpdateAll(ctx, s.ex, m)
	return err
}

// rotateSettings reads a batch at a time and rewrites as it goes. Each batch
// is read whole before anything in it is written, so no cursor is held open
// on the table being updated.
func (s pgTables) rotateSettings(ctx context.Context, reseal resealFunc) (int, error) {
	rotated := 0
	q := sentcopysetting.New().Order(sentcopysetting.TenantID.Asc()).Limit(pgRotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return rotated, err
		}
		for _, r := range rows {
			sealed, changed, err := reseal(ids.String(r.TenantID), r.MasterPassword)
			if err != nil {
				return rotated, err
			}
			if !changed {
				continue
			}
			m := sentcopysetting.MutateKey(r.TenantID)
			m.SetMasterPassword(sealed)
			if _, err := sentcopysetting.New().TenantIDEq(r.TenantID).UpdateAll(ctx, s.ex, m); err != nil {
				return rotated, err
			}
			rotated++
		}
		if len(rows) < pgRotateBatch {
			return rotated, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

func (s pgTables) rotateMailboxes(ctx context.Context, reseal resealFunc) (int, error) {
	rotated := 0
	q := sentcopymailbox.New().
		Order(sentcopymailbox.TenantID.Asc(), sentcopymailbox.Address.Asc()).
		Limit(pgRotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return rotated, err
		}
		for _, r := range rows {
			sealed, changed, err := reseal(ids.String(r.TenantID), r.Password)
			if err != nil {
				return rotated, err
			}
			if !changed {
				continue
			}
			m := sentcopymailbox.MutateKey(r.TenantID, r.Address)
			m.SetPassword(sealed)
			if _, err := sentcopymailbox.New().
				TenantIDEq(r.TenantID).
				AddressEq(r.Address).
				UpdateAll(ctx, s.ex, m); err != nil {
				return rotated, err
			}
			rotated++
		}
		if len(rows) < pgRotateBatch {
			return rotated, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

func pgMailboxFromRow(tenantID string, r sentcopymailbox.Row) *entities.Mailbox {
	return &entities.Mailbox{
		TenantID:  tenantID,
		Address:   r.Address,
		Username:  r.Username,
		Password:  r.Password,
		UpdatedAt: r.UpdatedAt,
	}
}
