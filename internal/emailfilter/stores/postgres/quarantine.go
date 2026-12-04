package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gsoultan/panmail/internal/emailfilter"
	"github.com/gsoultan/panmail/pkg/db"
)

type quarantineStore struct {
	conn db.Connection
}

// NewQuarantineStore stores decisions taken.
func NewQuarantineStore(conn db.Connection) emailfilter.QuarantineRepository {
	return &quarantineStore{conn: conn}
}

func (s *quarantineStore) Create(ctx context.Context, m *emailfilter.FilteredMessage) error {
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	recipients, err := json.Marshal(m.Recipients)
	if err != nil {
		return fmt.Errorf("encoding recipients: %w", err)
	}
	names, err := json.Marshal(m.AttachmentNames)
	if err != nil {
		return fmt.Errorf("encoding attachment names: %w", err)
	}
	matched, err := json.Marshal(m.Matched)
	if err != nil {
		return fmt.Errorf("encoding matched conditions: %w", err)
	}
	if m.Status == "" {
		m.Status = emailfilter.StatusPending
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	return t.createFiltered(ctx, m, encodedFiltered{
		recipients: recipients, attachmentNames: names, matched: matched,
	})
}

// encodedFiltered is a filtered message's JSON columns.
type encodedFiltered struct {
	recipients, attachmentNames, matched []byte
}

func (s *quarantineStore) Get(ctx context.Context, tenantID, id string) (*emailfilter.FilteredMessage, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	m, err := t.getFiltered(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, emailfilter.ErrNotFound
	}
	return m, nil
}

// defaultPageSize and maxPageSize bound a listing. A review queue is unbounded
// by nature — it grows for exactly as long as nobody looks at it — so a caller
// that asks for everything must not get everything.
const (
	defaultPageSize = 50
	maxPageSize     = 500
)

func (s *quarantineStore) List(ctx context.Context, tenantID string, f emailfilter.QuarantineFilter) ([]emailfilter.FilteredMessage, string, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, "", err
	}

	size := f.PageSize
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}

	// Keyset rather than OFFSET: the queue is written to while it is being
	// read, and an offset page would skip or repeat rows as rows arrive.
	out, err := t.listFiltered(ctx, tenantID, f, size+1)
	if err != nil {
		return nil, "", err
	}

	// One more than asked for is how we know there is a next page without a
	// second count query.
	var next string
	if len(out) > size {
		next = out[size-1].ID
		out = out[:size]
	}
	return out, next, nil
}

// reviewFiltered moves a message out of PENDING, and only out of PENDING.
//
// The status check is in the WHERE clause rather than in a read before the
// write. Two reviewers pressing release at the same moment is not a rare race:
// it is what happens when a queue is worked by more than one person, and the
// losing update has to affect zero rows rather than send the mail a second
// time.
func (s *quarantineStore) Review(ctx context.Context, tenantID, id string, status emailfilter.Status, reviewedBy, note string) (*emailfilter.FilteredMessage, error) {
	if !status.Terminal() {
		return nil, fmt.Errorf("emailfilter: %q is not a review outcome", status)
	}
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}

	affected, err := t.reviewFiltered(ctx, tenantID, id, status, reviewedBy, note, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		// Either it does not exist, or somebody else already decided. Telling
		// the two apart costs a read and matters to the caller, because one is
		// a bad id and the other is a lost race.
		if _, err := s.Get(ctx, tenantID, id); err != nil {
			return nil, err
		}
		return nil, emailfilter.ErrAlreadyReviewed
	}
	return s.Get(ctx, tenantID, id)
}

// Expire moves holds whose deadline has passed to EXPIRED, and returns them.
//
// Three statements rather than one UPDATE ... RETURNING, matching the webhook
// delivery store, so the statements are the same on both engines; the extra
// round trip is on a sweep that runs once a day.
//
// The middle statement is the one that matters. Its status = 'PENDING' guard
// is what makes the transition atomic, so a reviewer who decides between the
// select and the update keeps their decision and is not announced as an
// expiry. The final read then keeps only rows that really are EXPIRED, which
// is why a concurrent decision cannot produce a wrong notification.
func (s *quarantineStore) Expire(ctx context.Context, now time.Time, limit int) ([]emailfilter.FilteredMessage, error) {
	if limit <= 0 {
		limit = maxPageSize
	}
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.expireDue(ctx, now.UTC(), limit)
}

// PruneTerminal deletes decisions that are over, by when they were decided:
// a review at reviewed_at, an expiry at expires_at, and a reject or tag --
// decided when it was recorded, and never reviewed -- at created_at, the
// first of the three that is set. A hold still PENDING is never taken,
// however old it is.
func (s *quarantineStore) PruneTerminal(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}
	return t.pruneFiltered(ctx, before.UTC())
}
