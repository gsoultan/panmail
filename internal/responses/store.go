package responses

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/pkg/db"
)

var errNotConnected = errors.New("database not connected")

// maxListed bounds how many responses one send's details give: two kinds for
// each delivery the details show.
const maxListed = 2000

// Store keeps responses in the shared database. The work is in tables_pg.go
// and its generated SQLite twin.
type Store struct {
	conn db.Connection
}

// NewStore builds the store.
func NewStore(conn db.Connection) *Store { return &Store{conn: conn} }

type tables interface {
	save(ctx context.Context, rs []Response) error
	list(ctx context.Context, tenantID, messageID string) ([]Response, error)
	external(ctx context.Context, tenantID, externalID string) (messageID, subject string, ok bool, err error)
	prune(ctx context.Context, ch Channel, before time.Time) (int64, error)
}

func (s *Store) tables() (tables, error) {
	if s.conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteResponses{ex: st.DB}, nil
	}
	return pgResponses{ex: st.DB}, nil
}

// Save writes responses, each over the one of the same send and kind. One
// that only knows the provider's id for its message is filed under the send
// that id was given to, or under the id itself when no such send is known.
func (s *Store) Save(ctx context.Context, rs []Response) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	var out []Response
	for _, r := range rs {
		if r.MessageID == "" {
			// The send may be in this very batch, so what comes before is
			// written first.
			if err := t.save(ctx, out); err != nil {
				return err
			}
			out = out[:0]
			mid, subject, ok, err := t.external(ctx, r.TenantID, r.ExternalID)
			if err != nil {
				return err
			}
			if ok {
				r.MessageID, r.Subject = mid, subject
			} else {
				r.MessageID = r.ExternalID
			}
			r.ExternalID = ""
		}
		out = append(out, r)
	}
	return t.save(ctx, out)
}

// List gives a send's responses, by Panmail's id for it or the provider's.
func (s *Store) List(ctx context.Context, tenantID, messageID string) ([]Response, error) {
	if messageID == "" {
		return nil, nil
	}
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	rs, err := t.list(ctx, tenantID, messageID)
	if err != nil || len(rs) > 0 {
		return rs, err
	}
	key := ExternalKey(messageID)
	mid, _, ok, err := t.external(ctx, tenantID, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		if key == messageID {
			return nil, nil
		}
		mid = key
	}
	return t.list(ctx, tenantID, mid)
}

// Pruner deletes the responses of some channels past their age.
type Pruner struct {
	store    *Store
	channels []Channel
}

// Pruner prunes the given channels.
func (s *Store) Pruner(channels ...Channel) *Pruner { return &Pruner{store: s, channels: channels} }

// PruneBefore deletes what was answered before the cutoff.
func (p *Pruner) PruneBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := p.store.tables()
	if err != nil {
		return 0, err
	}
	var total int64
	for _, ch := range p.channels {
		n, err := t.prune(ctx, ch, before)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
