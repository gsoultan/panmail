package usecases

import (
	"context"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"google.golang.org/protobuf/encoding/protojson"
)

type panickingEmailUsecase struct{ mockEmailUsecase }

func (p *panickingEmailUsecase) SendEmail(context.Context, string, *panmailv1.SendEmailRequest) (*panmailv1.SendEmailResponse, error) {
	panic("nil map write deep in a renderer")
}

// A message whose send panics used to be recovered and dropped on the floor:
// the row stayed claimed with no attempt charged, and after every lease it
// was picked up and panicked again, for ever. It now fails once, as a
// rejection that blames no recipient.
func TestAPoisonedOutboxMessageFailsOnceAndSuppressesNoOne(t *testing.T) {
	outbox := &workerMockOutboxRepo{}
	send := &panickingEmailUsecase{}
	sup := &mockSuppressionUsecase{}
	w := NewQueueWorker(outbox, send, sup, &mockTenantUsecase{}, time.Second).(*queueWorker)

	req := panmailv1.SendEmailRequest{To: []string{"a@example.com"}, From: "noreply@example.com", Subject: "x", Body: "x"}
	raw, _ := protojson.Marshal(&req)
	outbox.emails = []*entities.OutboxEmail{{
		ID: "msg-1", TenantID: "tenant1", Request: raw, Status: entities.OutboxStatusPending, NextRetryAt: time.Now(),
	}}
	w.processPending(context.Background())

	if outbox.lastUpdate == nil || outbox.lastUpdate.Status != entities.OutboxStatusFailed || outbox.lastUpdate.RetryCount != 1 {
		t.Fatalf("row = %+v, want failed after one attempt", outbox.lastUpdate)
	}
	for _, ty := range send.recorded {
		if ty != panmailv1.EmailEventType_EMAIL_EVENT_TYPE_REJECTED {
			t.Fatalf("recorded %v, want REJECTED", send.recorded)
		}
	}
	if len(send.recorded) == 0 {
		t.Fatal("no outcome recorded")
	}
	if len(sup.suppressedEmails) != 0 {
		t.Fatalf("suppressed %v for our own bug", sup.suppressedEmails)
	}
}
