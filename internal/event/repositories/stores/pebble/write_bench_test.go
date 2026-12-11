package pebble

import (
	"context"
	"fmt"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
)

// BenchmarkEventWrite measures what one recorded event costs the writer,
// including its share of the batch it is committed in. Two events are written
// for every delivered recipient, so B/op here is paid twice per send.
//
// The batch the writer commits used to be replaced by a new one each time, so
// its buffer was regrown from nothing on every flush -- a third of all the
// bytes a send allocated end to end. It is reset and reused now; a change that
// goes back to a fresh batch shows here as a jump in B/op.
func BenchmarkEventWrite(b *testing.B) {
	s, err := NewStore(b.TempDir())
	if err != nil {
		b.Fatalf("NewStore: %v", err)
	}
	b.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	ids := make([]string, b.N)
	for i := range ids {
		ids[i] = fmt.Sprintf("e%09d", i)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if err := s.Write(ctx, &entities.EmailEvent{
			ID: ids[i], TenantID: retentionTenant, MessageID: "m" + ids[i][6:],
			Type:      panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED,
			Recipient: "someone@example.com", Subject: "Your receipt",
			Timestamp: base.Add(time.Duration(i) * time.Second),
		}); err != nil {
			b.Fatalf("Write: %v", err)
		}
	}
	// The writer is asynchronous: the cost is not paid until it lands.
	deadline := time.Now().Add(30 * time.Second)
	for {
		if got, _ := s.GetByID(ctx, retentionTenant, ids[b.N-1]); got != nil {
			break
		}
		if time.Now().After(deadline) {
			b.Fatal("the events never became readable")
		}
		time.Sleep(time.Millisecond)
	}
}
