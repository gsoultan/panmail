package worker

import (
	"context"
	"testing"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
)

type panickingSubs struct{ fakeSubs }

func (p *panickingSubs) GetSubscription(context.Context, string, string) (*entities.Webhook, error) {
	panic("corrupt subscription row")
}

// A notification whose attempt panics fails on its own. Before, the panic
// ran in a worker goroutine with no recover, and took the whole process
// down -- every channel's delivery with it.
func TestAPanickingNotificationFailsWithoutCrashing(t *testing.T) {
	deliveries := newMemDeliveries()
	subs := &panickingSubs{}
	subs.set(&entities.Webhook{ID: "sub-1", TenantID: wTenant, URL: "http://127.0.0.1:1", Active: true})
	w := newWorker(deliveries, subs)
	w.Enqueue(wTenant, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_BOUNCED, map[string]any{"id": "m1"})
	w.processDue(context.Background())

	rows := deliveries.all()
	if len(rows) != 1 || rows[0].Status != entities.DeliveryStatusFailed {
		t.Fatalf("rows = %+v, want one failed", rows)
	}
}
