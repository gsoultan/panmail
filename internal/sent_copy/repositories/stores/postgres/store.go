// Package postgres stores Sent copies settings, mailbox logins and the copies
// waiting to be filed.
package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/gsoultan/panmail/internal/sent_copy/entities"
	"github.com/gsoultan/panmail/internal/sent_copy/repositories"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// ErrNoEncryptionKey is returned when a password would have to be written in
// the clear. Every other stored credential in this gateway is sealed with the
// data key, and a mailbox password must not be the exception.
var ErrNoEncryptionKey = errors.New(
	"sent copies: a mailbox password cannot be stored because no data encryption key is configured")

type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// NewStore builds the store. A nil keyring is accepted: NONE and Bcc to sender
// store no password, and work without a data key.
func NewStore(conn db.Connection, keyring *secrets.Keyring) repositories.Repository {
	return &store{conn: conn, keyring: keyring}
}

// sentCopyTables is what the store asks of the database. Passwords cross it
// sealed; sealing is the store's.
type sentCopyTables interface {
	getSettings(ctx context.Context, tenantID string) (*entities.Settings, error)
	saveSettings(ctx context.Context, set *entities.Settings, sealed string) error
	listMailboxes(ctx context.Context, tenantID string) ([]*entities.Mailbox, error)
	getMailbox(ctx context.Context, tenantID, address string) (*entities.Mailbox, error)
	saveMailbox(ctx context.Context, m *entities.Mailbox, sealed string) error
	deleteMailbox(ctx context.Context, tenantID, address string) (bool, error)
	enqueueJob(ctx context.Context, job *entities.Job, now int64) error
	claimJobs(ctx context.Context, now, staleBefore int64, limit int) ([]*entities.Job, error)
	completeJob(ctx context.Context, id, claimToken string) error
	rescheduleJob(ctx context.Context, id, claimToken string, attempts int, next int64, lastError string) error

	// rotateSettings and rotateMailboxes pass every stored password to
	// reseal and write back the ones it changes, reporting how many.
	rotateSettings(ctx context.Context, reseal resealFunc) (int, error)
	rotateMailboxes(ctx context.Context, reseal resealFunc) (int, error)
}

// resealFunc re-seals one stored value under the primary key, reporting
// whether it needed to.
type resealFunc func(tenantID, stored string) (string, bool, error)

// maxMailboxesPerTenant bounds one tenant's mailbox list: a ceiling on a
// runaway, not a page.
const maxMailboxesPerTenant = 100_000

var errNotConnected = errors.New("database not connected")

func (s *store) tables() (sentCopyTables, error) {
	if s.conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteTables{ex: st.DB}, nil
	}
	return pgTables{ex: st.DB}, nil
}

func (s *store) GetSettings(ctx context.Context, tenantID string) (*entities.Settings, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.getSettings(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the Sent copies setting: %w", err)
	}
	if out == nil {
		return nil, nil
	}
	if out.MasterPassword, err = s.unseal(out.MasterPassword); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *store) SaveSettings(ctx context.Context, set *entities.Settings) error {
	sealed, err := s.seal(set.MasterPassword)
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.saveSettings(ctx, set, sealed); err != nil {
		return fmt.Errorf("failed to save the Sent copies setting: %w", err)
	}
	return nil
}

func (s *store) ListMailboxes(ctx context.Context, tenantID string) ([]*entities.Mailbox, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listMailboxes(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list Sent copies mailboxes: %w", err)
	}
	for _, m := range out {
		if m.Password, err = s.unseal(m.Password); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *store) GetMailbox(ctx context.Context, tenantID, address string) (*entities.Mailbox, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getMailbox(ctx, tenantID, address)
	if err != nil {
		return nil, fmt.Errorf("failed to read a Sent copies mailbox: %w", err)
	}
	if m == nil {
		return nil, nil
	}
	if m.Password, err = s.unseal(m.Password); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *store) SaveMailbox(ctx context.Context, m *entities.Mailbox) error {
	sealed, err := s.seal(m.Password)
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.saveMailbox(ctx, m, sealed); err != nil {
		return fmt.Errorf("failed to save a Sent copies mailbox: %w", err)
	}
	return nil
}

func (s *store) DeleteMailbox(ctx context.Context, tenantID, address string) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	deleted, err := t.deleteMailbox(ctx, tenantID, address)
	if err != nil {
		return false, fmt.Errorf("failed to delete a Sent copies mailbox: %w", err)
	}
	return deleted, nil
}

func (s *store) EnqueueJob(ctx context.Context, job *entities.Job, now time.Time) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.enqueueJob(ctx, job, now.Unix()); err != nil {
		return fmt.Errorf("failed to queue a Sent copy: %w", err)
	}
	return nil
}

// ClaimJobs claims each due job with a compare-and-set on its previous token,
// so two instances that read the same candidates claim each one only once.
func (s *store) ClaimJobs(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Job, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	return t.claimJobs(ctx, now.Unix(), now.Add(-lease).Unix(), limit)
}

func (s *store) CompleteJob(ctx context.Context, id, claimToken string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.completeJob(ctx, id, claimToken); err != nil {
		return fmt.Errorf("failed to finish a Sent copy: %w", err)
	}
	return nil
}

func (s *store) RescheduleJob(ctx context.Context, id, claimToken string, attempts int, next time.Time, lastError string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.rescheduleJob(ctx, id, claimToken, attempts, next.Unix(), lastError); err != nil {
		return fmt.Errorf("failed to reschedule a Sent copy: %w", err)
	}
	return nil
}

// seal encrypts a password, or refuses. Empty stays empty, so "no password
// stored" is visible in the column itself.
func (s *store) seal(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	if s.keyring == nil {
		return "", ErrNoEncryptionKey
	}
	sealed, err := s.keyring.Encrypt(password)
	if err != nil {
		return "", fmt.Errorf("failed to encrypt a Sent copies password: %w", err)
	}
	return sealed, nil
}

func (s *store) unseal(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if s.keyring == nil {
		return "", ErrNoEncryptionKey
	}
	plain, err := s.keyring.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt a Sent copies password: %w", err)
	}
	return plain, nil
}

func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("failed to make a claim token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// RotateSecrets rewrites every stored password under the keyring's primary
// key: the IMAP master password on each tenant's settings, and each mailbox
// login.
//
// Values already on the primary key are skipped, so the pass is idempotent and
// an interrupted run resumes by running it again. Not tenant-scoped: a key
// still holding one tenant's rows is a key that cannot be retired.
func (s *store) RotateSecrets(ctx context.Context) (rotated int, err error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}

	reseal := func(tenantID, stored string) (string, bool, error) {
		if !s.keyring.NeedsRotation(stored) {
			return "", false, nil
		}
		// A failure here means a key is missing, and rewriting the row anyway
		// would replace a recoverable password with an unreadable one.
		plain, err := s.keyring.Decrypt(stored)
		if err != nil {
			return "", false, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		sealed, err := s.keyring.Encrypt(plain)
		if err != nil {
			return "", false, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		return sealed, true, nil
	}

	passes := []struct {
		what string
		run  func(context.Context, resealFunc) (int, error)
	}{
		{"Sent copies settings", t.rotateSettings},
		{"Sent copies mailbox", t.rotateMailboxes},
	}
	for _, p := range passes {
		n, err := p.run(ctx, reseal)
		rotated += n
		if err != nil {
			return rotated, fmt.Errorf("%s: %w", p.what, err)
		}
	}
	return rotated, nil
}
