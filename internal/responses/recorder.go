package responses

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

const (
	queueSize    = 2048
	batchSize    = 200
	queueWait    = time.Second
	writeTimeout = 10 * time.Second
)

// Recorder saves responses behind the sends: Save puts one on a queue, and
// Start writes the queue in batches. While Start is not running, Save writes
// at once.
type Recorder struct {
	store   *Store
	queue   chan Response
	running atomic.Bool
}

// NewRecorder builds a recorder over store.
func NewRecorder(store *Store) *Recorder {
	return &Recorder{store: store, queue: make(chan Response, queueSize)}
}

// Save keeps a response, replacing the one of the same send and kind. An
// answer with nothing in it is not kept. It masks credentials first, and
// drops the response with a warning rather than hold a send up when the
// database cannot keep pace.
func (r *Recorder) Save(ctx context.Context, resp Response) {
	if r == nil || (resp.Body == "" && resp.HTTPStatus == 0) {
		return
	}
	resp.Body = Clean(resp.Body)
	resp.ExternalID = ExternalKey(resp.ExternalID)
	if resp.MessageID == "" && resp.ExternalID == "" {
		return
	}
	if !r.running.Load() {
		r.write(ctx, []Response{resp})
		return
	}
	select {
	case r.queue <- resp:
		return
	default:
	}
	t := time.NewTimer(queueWait)
	defer t.Stop()
	select {
	case r.queue <- resp:
	case <-t.C:
		slog.Warn("responses: the queue is full; a provider response was not kept", "message_id", resp.MessageID)
	}
}

// Start writes the queue until ctx ends, then what is left in it.
func (r *Recorder) Start(ctx context.Context) {
	r.running.Store(true)
	for {
		select {
		case resp := <-r.queue:
			r.write(ctx, r.fill(resp))
		case <-ctx.Done():
			// From here on a send that finishes late writes its own.
			r.running.Store(false)
			for {
				select {
				case resp := <-r.queue:
					r.write(ctx, r.fill(resp))
				default:
					return
				}
			}
		}
	}
}

// fill takes what else is waiting, up to a batch.
func (r *Recorder) fill(first Response) []Response {
	batch := []Response{first}
	for len(batch) < batchSize {
		select {
		case resp := <-r.queue:
			batch = append(batch, resp)
		default:
			return batch
		}
	}
	return batch
}

func (r *Recorder) write(ctx context.Context, batch []Response) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	err := r.store.Save(ctx, batch)
	if err == nil {
		return
	}
	if len(batch) == 1 {
		slog.Warn("responses: a provider response was not kept", "message_id", batch[0].MessageID, "error", err)
		return
	}
	// One bad row, such as a send of a tenant deleted meanwhile, must not
	// cost the others theirs.
	for _, resp := range batch {
		if ctx.Err() != nil {
			slog.Warn("responses: provider responses were not kept", "error", ctx.Err())
			return
		}
		if err := r.store.Save(ctx, []Response{resp}); err != nil {
			slog.Warn("responses: a provider response was not kept", "message_id", resp.MessageID, "error", err)
		}
	}
}
