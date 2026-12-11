//go:build soak

package usecases

import (
	"context"
	"io"
	"log/slog"
	"os"
	"runtime"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"google.golang.org/protobuf/encoding/protojson"
)

// TestSoakDeliveryHoldsMemoryAndGoroutinesFlat delivers messages through the
// worker for PANMAIL_SOAK_DURATION (default one minute) and fails if the live
// heap or the goroutine count grows once it has warmed up. A per-message leak
// is invisible in a unit test and obvious over a few hundred thousand
// messages; the nightly job runs this for ten minutes.
//
//	PANMAIL_SOAK_DURATION=10m go test -tags soak -run '^TestSoak' -timeout 30m ./internal/email/usecases/
func TestSoakDeliveryHoldsMemoryAndGoroutinesFlat(t *testing.T) {
	duration := time.Minute
	if raw := os.Getenv("PANMAIL_SOAK_DURATION"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			t.Fatalf("PANMAIL_SOAK_DURATION: %v", err)
		}
		duration = d
	}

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
	raw, err := protojson.Marshal(&req)
	if err != nil {
		t.Fatal(err)
	}

	// A stored template rendered per message, as a template_id send does, in
	// both engines' syntax: the Go-syntax one strands a raymond lexer
	// goroutine on every parse failure unless the failure is remembered.
	renderer := NewTemplateRenderer()
	templateData := map[string]any{"name": "Ada", "Name": "Ada"}

	deliver := func() {
		for _, tpl := range []string{"Your receipt, {{.Name}}", "Thanks, {{name}}."} {
			if _, err := renderer.Render(tpl, templateData, false); err != nil {
				t.Fatalf("Render(%q): %v", tpl, err)
			}
		}
		h.events.events = h.events.events[:0]
		h.events.messages = h.events.messages[:0]
		h.outbox.emails = append(h.outbox.emails[:0], &entities.OutboxEmail{
			ID: "msg-1", TenantID: testTenantID, Request: raw,
			Status: entities.OutboxStatusPending, NextRetryAt: time.Now(),
		})
		h.worker.processPending(context.Background())
	}

	sample := func() (heap uint64, goroutines int) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse, runtime.NumGoroutine()
	}

	// Warm caches, pools and the runtime before taking the baseline.
	warmUntil := time.Now().Add(min(duration/10, 10*time.Second))
	for time.Now().Before(warmUntil) {
		deliver()
	}
	baseHeap, baseGoroutines := sample()
	peakHeap, peakGoroutines := baseHeap, baseGoroutines

	var sent int
	end := time.Now().Add(duration)
	nextSample := time.Now().Add(duration / 20)
	for time.Now().Before(end) {
		deliver()
		sent++
		if time.Now().After(nextSample) {
			heap, goroutines := sample()
			peakHeap, peakGoroutines = max(peakHeap, heap), max(peakGoroutines, goroutines)
			nextSample = time.Now().Add(duration / 20)
		}
	}
	if h.attempts["someone@example.com"] < sent {
		t.Fatalf("%d sends reached the provider for %d deliveries", h.attempts["someone@example.com"], sent)
	}

	endHeap, endGoroutines := sample()
	t.Logf("%d messages in %v: heap in use %d KiB at baseline, %d KiB peak, %d KiB at end; goroutines %d, %d, %d",
		sent, duration, baseHeap>>10, peakHeap>>10, endHeap>>10, baseGoroutines, peakGoroutines, endGoroutines)

	// Flat, with room for the runtime's own noise: a leak of even a few
	// bytes per message is megabytes by now.
	if limit := baseHeap + baseHeap/4 + 4<<20; endHeap > limit {
		t.Errorf("heap in use grew from %d KiB to %d KiB over %d messages", baseHeap>>10, endHeap>>10, sent)
	}
	if endGoroutines > baseGoroutines+2 {
		t.Errorf("goroutines grew from %d to %d over %d messages", baseGoroutines, endGoroutines, sent)
	}
}
