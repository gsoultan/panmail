package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
	"github.com/gsoultan/panmail/internal/event/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// Store reads and writes delivery events and stored messages in the shared
// database, and delegates the rest to a local store.
//
// The split is not arbitrary. Events and messages are what the dashboard reads
// and what every instance must agree about — that is the correctness problem
// docs/design/0002-shared-event-store.md exists for. Archives are files on a
// disk and resource metrics describe *this* process; neither means anything
// pooled across instances, so both stay where they are.
//
// Writes go through the same batching Writer used for the shadow phase, so the
// send path's cost for an event is still one channel send.
type Store struct {
	conn   db.Connection
	writer *Writer

	// local is the Pebble store. It keeps archives and resource metrics, it is
	// what Close closes, and unless stopPebble is set it still receives every
	// event and message.
	local stores.EventRepository

	// stopPebble ends the local event and message writes.
	//
	// Off by default, and that is the whole safety story for switching reads:
	// while Pebble is still written, reverting to it is a restart, because it
	// has everything. Setting this is the step that cannot be undone that way —
	// events written while it is on exist only in the database, so a revert
	// leaves a hole exactly as wide as the time it was set.
	stopPebble bool
}

// Asserted at compile time, because the interface has fifteen methods split
// across two files and a delegation list. A method added to EventRepository
// that nobody implements here should fail the build rather than surface as a
// nil panic the first time the dashboard calls it.
var _ stores.EventRepository = (*Store)(nil)

// NewStore composes the shared store over a local one. Reads come from the
// database; writes go to both, so a revert is a restart.
func NewStore(conn db.Connection, local stores.EventRepository, writer *Writer) *Store {
	return &Store{conn: conn, local: local, writer: writer}
}

// NewShadow builds the shared store as the shadow for stores.WithShadow: it
// writes the database only.
//
// The shadow phase wraps the local store as the primary, and the wrapper
// already writes every event and body to it. A shadow that mirrored to the
// same local store as well, as NewStore does, wrote each of them there twice —
// harmless for the rows, which land on the same key, but every counter was
// merged twice, so the dashboard's figures doubled for as long as the shadow
// ran.
func NewShadow(conn db.Connection, local stores.EventRepository, writer *Writer) *Store {
	return NewStore(conn, local, writer).WithoutLocalWrites()
}

// WithoutLocalWrites stops the local event and message writes.
//
// The last step of docs/design/0002-shared-event-store.md, and the only one a
// restart does not undo. Separate from NewStore so that taking it is a
// deliberate act rather than a consequence of switching reads — which is the
// distinction the first version of this store lost by writing only to the
// database as soon as reads moved.
func (s *Store) WithoutLocalWrites() *Store {
	s.stopPebble = true
	return s
}

// Write queues an event on the batching writer.
//
// It returns nil rather than the writer's outcome because there is no outcome
// to return: the write is asynchronous by design, and a caller on the send
// path has nothing useful to do with a failure it would learn about later.
// panmail_event_shadow_failed_total is where a failure shows up.
func (s *Store) Write(ctx context.Context, e *entities.EmailEvent) error {
	s.writer.Write(e)
	if s.stopPebble {
		return nil
	}
	// Still written locally, so that reverting to Pebble reads is a restart
	// rather than an acceptance of a gap. Its failure is not returned: the
	// database has the event, and nothing reads Pebble in this mode.
	if err := s.local.Write(ctx, e); err != nil {
		slog.Warn("could not mirror a delivery event to the local store",
			"error", err, "id", e.ID)
	}
	return nil
}

// WriteMessage stores the message body.
//
// Synchronous, unlike events. There is one per message rather than three, it
// happens once at admission rather than on every state change, and the Content
// tab is unreadable without it — so the ordering guarantee is worth the write.
func (s *Store) WriteMessage(ctx context.Context, m *entities.EmailMessage) error {
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	if m == nil {
		return errors.New("message is required")
	}
	if err := t.writeMessage(ctx, m); err != nil {
		return err
	}

	if s.stopPebble {
		return nil
	}
	if err := s.local.WriteMessage(ctx, m); err != nil {
		slog.Warn("could not mirror a stored message to the local store",
			"error", err, "id", m.ID)
	}
	return nil
}

func (s *Store) GetMessage(ctx context.Context, tenantID, messageID string) (*entities.EmailMessage, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.getMessage(ctx, tenantID, messageID)
}

// GetLatestMessageForRecipient is the fallback used when an event arrives with
// no message id — a provider webhook that names only the address.
//
// It joins through the events table rather than searching the recipient lists,
// because the lists are stored whole and are not queryable, and because an
// event is the only record that ties an address to a message.
func (s *Store) GetLatestMessageForRecipient(ctx context.Context, tenantID, recipient string) (*entities.EmailMessage, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.latestMessageFor(ctx, tenantID, recipient)
}

// BackfillMessageProvider records the provider on a stored message that does
// not name one yet: one UPDATE of one column, rather than reading the body
// with its attachments and writing all of it back. A message that already
// names a provider is left alone, as is one that is not there.
func (s *Store) BackfillMessageProvider(ctx context.Context, tenantID, messageID, providerID string) error {
	t, err := tablesOf(s.conn)
	if err != nil {
		return err
	}
	if err := t.backfillMessageProvider(ctx, tenantID, messageID, providerID); err != nil {
		return err
	}

	if s.stopPebble {
		return nil
	}
	// Mirrored like the body it belongs to, so reverting to local reads finds
	// the provider there too.
	if b, ok := s.local.(stores.MessageProviderBackfiller); ok {
		if err := b.BackfillMessageProvider(ctx, tenantID, messageID, providerID); err != nil {
			slog.Warn("could not mirror a message's provider to the local store",
				"error", err, "id", messageID)
		}
	}
	return nil
}

// TruncateMessagesBefore deletes stored bodies older than the cutoff, from the
// database and from the local store.
//
// Both, because unless -stop-local-events is set every body is mirrored to the
// local store — and even when it is, the local store still holds whatever was
// written before. Bodies are never archived, so there is nothing to do once
// rather than twice here: each copy is simply deleted. The count returned is
// the database's; the local pass logs its own.
func (s *Store) TruncateMessagesBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.local.TruncateMessagesBefore(ctx, before)
	logMirrorPrune("messages", n)
	if err != nil {
		return 0, fmt.Errorf("local store: %w", err)
	}
	return s.DeleteMessagesBefore(ctx, before)
}

// DeleteMessagesBefore deletes stored bodies older than the cutoff from the
// database alone. See stores.SharedPruner.
func (s *Store) DeleteMessagesBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}
	return t.deleteMessagesBefore(ctx, before)
}

// --- delegated to the local store ---
//
// Archives are files on this instance's disk and resource metrics describe
// this process. Neither is meaningful pooled across instances, so both stay.

func (s *Store) ListArchives(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]entities.ArchiveInfo, string, error) {
	return s.local.ListArchives(ctx, tenantID, pageSize, pageToken)
}

func (s *Store) GetArchive(ctx context.Context, tenantID, id string) ([]byte, string, error) {
	return s.local.GetArchive(ctx, tenantID, id)
}

func (s *Store) PruneArchivesBefore(ctx context.Context, before time.Time) (int64, error) {
	return s.local.PruneArchivesBefore(ctx, before)
}

func (s *Store) WriteResourceMetric(ctx context.Context, cpu float64, mem uint64, load15 float64) error {
	return s.local.WriteResourceMetric(ctx, cpu, mem, load15)
}

func (s *Store) GetResourceHistory(ctx context.Context, since time.Time) ([]entities.ResourcePoint, error) {
	return s.local.GetResourceHistory(ctx, since)
}

// Close stops the writer and then closes the local store.
//
// In that order: the writer's final flush needs the database, and closing the
// local store first would be closing the thing archives are served from while
// a flush is still in flight.
func (s *Store) Close() error {
	s.StopWriter()
	return s.local.Close()
}

// Checkpoint snapshots the local store, which still holds archives' source
// and resource history, and in most deployments every event and body too.
// Without it a backup of a gateway in shared mode refused to run at all,
// reporting that events.db could not snapshot itself. The database is backed
// up by its own tooling, which the manifest says.
func (s *Store) Checkpoint(dir string) error {
	cp, ok := s.local.(interface{ Checkpoint(dir string) error })
	if !ok {
		return errors.New("the local event store cannot snapshot itself")
	}
	return cp.Checkpoint(dir)
}

// DiskUsage reports the local store's size. The database's is its own
// operator's to measure, and is not on this disk.
func (s *Store) DiskUsage() int64 {
	if sized, ok := s.local.(interface{ DiskUsage() int64 }); ok {
		return sized.DiskUsage()
	}
	return 0
}

// StopWriter flushes and stops the batching writer without closing the local
// store. It is what the shadow wrapper calls on the way down, since there the
// local store is the primary and is closed by the wrapper itself.
func (s *Store) StopWriter() {
	if s.writer != nil {
		s.writer.Stop()
	}
}

// --- encoding ---

// encodeList stores an address list as JSON text, or reports there is none.
func encodeList(v []string) (string, bool) {
	if len(v) == 0 {
		return "", false
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// encodeAttachments stores the attachments as JSON.
//
// encoding/json rather than protojson, deliberately and against the instinct
// that generated protobuf types want protojson. This column is not a public
// contract — nothing outside this store reads it — and the Pebble store it
// replaces marshalled the whole entity with encoding/json. Matching that means
// a message written before the move and one written after decode identically,
// which is what step three depends on. Content is a []byte field and
// encoding/json base64s it, so it round-trips intact.
func encodeAttachments(a []*panmailv1.Attachment) (string, bool) {
	if len(a) == 0 {
		return "", false
	}
	encoded, err := json.Marshal(a)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func decodeList(v string, into *[]string) {
	if v != "" {
		_ = json.Unmarshal([]byte(v), into)
	}
}
