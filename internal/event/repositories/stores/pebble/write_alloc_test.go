package pebble

import (
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
)

// performWrite builds every key of an event in one reused buffer and
// encodes the event once. It used to allocate each key separately and box
// its buffer into a sync.Pool on the way out: 23 allocations per event,
// twice per delivered recipient. What is left is the JSON encoding and the
// batch's own copy of the latest-event pointer.
//
// The budget is the measured count with no slack: any allocation added to
// the writer's per-event path fails it, which is the point.
func TestWritingAnEventStaysWithinItsAllocationBudget(t *testing.T) {
	const budget = 6

	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	st := s.(*store)

	batch := st.db.NewBatch()
	defer batch.Close()
	latest := map[string]string{}
	e := &entities.EmailEvent{
		ID: "e1", TenantID: retentionTenant, MessageID: "m1",
		Type:      panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED,
		Recipient: "someone@example.com", Subject: "Your receipt",
		Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	// Warm the scratch buffers and the batch, as a running writer has them.
	_ = st.performWrite(batch, e, latest)

	got := testing.AllocsPerRun(200, func() {
		batch.Reset()
		clear(latest)
		_ = st.performWrite(batch, e, latest)
	})
	if got > budget {
		t.Fatalf("writing one event allocated %.0f times, budget %d", got, budget)
	}
}
