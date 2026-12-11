package usecases

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"github.com/gsoultan/panmail/pkg/allocbudget"
	"google.golang.org/protobuf/encoding/protojson"
)

// One queued message to one recipient, through the worker to a stubbed
// provider: claim, decode, render, harden, track, hand off, record. The
// provider's own work (MIME and DKIM, in gsmail) is outside it.
//
// The budget is the measured count. It includes the test's fakes and one
// allocation to re-queue the row, which a real pass does not make, so it is
// a ceiling for regressions and not the production figure; that comes from
// the end-to-end benchmark in docs.
//
// 157 when this test was written; 150 after the open pixel was built in one
// buffer. Most of what remains is not one thing: the recipient address is
// parsed by net/mail four times (about 20), the lease and send contexts and
// their timers (about 25), decoding the queued request with protojson, and
// gsmail's List-Unsubscribe headers.
func TestDeliveringToOneRecipientStaysWithinItsAllocationBudget(t *testing.T) {
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	h := newOutcomeHarness(t, "someone@example.com")
	req := panmailv1.SendEmailRequest{
		ProviderId: testProviderID, From: "noreply@example.com", To: []string{"someone@example.com"},
		Subject:  "Your receipt",
		Body:     "Thanks for your order.",
		BodyHtml: `<html><body><p>Thanks for your <a href="https://example.com/order/42">order</a>.</p><p><a href="https://example.com/help">Help</a></p></body></html>`,
	}
	raw, _ := protojson.Marshal(&req)
	template := entities.OutboxEmail{
		ID: "msg-1", TenantID: testTenantID, Request: raw,
		Status: entities.OutboxStatusPending,
	}
	queue := func() {
		// A fresh delivery history, or the worker sees the last run's
		// delivery and skips the send.
		h.events.events = h.events.events[:0]
		h.events.messages = h.events.messages[:0]
		row := template
		row.NextRetryAt = time.Now()
		h.outbox.emails = append(h.outbox.emails[:0], &row)
	}

	queue()
	h.worker.processPending(context.Background())
	if len(h.outbox.emails) != 0 || h.attempts["someone@example.com"] != 1 {
		t.Fatal("the message was not delivered")
	}

	allocbudget.Check(t, "delivering one message to one recipient", 150, func() {
		queue()
		h.worker.processPending(context.Background())
	})
}

func BenchmarkDeliverOneRecipient(b *testing.B) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	h := newOutcomeHarness(&testing.T{}, "someone@example.com")
	req := panmailv1.SendEmailRequest{
		ProviderId: testProviderID, From: "noreply@example.com", To: []string{"someone@example.com"},
		Subject: "Your receipt", Body: "Thanks for your order.",
		BodyHtml: `<html><body><p>Thanks for your <a href="https://example.com/order/42">order</a>.</p><p><a href="https://example.com/help">Help</a></p></body></html>`,
	}
	raw, _ := protojson.Marshal(&req)
	b.ReportAllocs()
	for b.Loop() {
		h.events.events = h.events.events[:0]
		h.events.messages = h.events.messages[:0]
		h.outbox.emails = append(h.outbox.emails[:0], &entities.OutboxEmail{
			ID: "msg-1", TenantID: testTenantID, Request: raw,
			Status: entities.OutboxStatusPending, NextRetryAt: time.Now(),
		})
		h.worker.processPending(context.Background())
	}
	if h.attempts["someone@example.com"] < b.N {
		b.Fatalf("%d sends for %d iterations", h.attempts["someone@example.com"], b.N)
	}
}
