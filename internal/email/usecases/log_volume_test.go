package usecases

import (
	"context"
	"log/slog"
	"sync"
	"testing"
)

// countingHandler counts the Info records a logger at Info keeps. Warnings
// and errors are not volume: they are the lines an operator needs.
type countingHandler struct {
	mu    sync.Mutex
	kept  []string
	level slog.Level
}

func (h *countingHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }
func (h *countingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level == slog.LevelInfo {
		h.kept = append(h.kept, r.Message)
	}
	return nil
}
func (h *countingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *countingHandler) WithGroup(string) slog.Handler      { return h }

// A delivered recipient costs one Info line, whatever the batch around it.
//
// Each line is encoded to JSON and written to the log store as well as stdout.
// The send path used to log a batch claimed, a message picked up, delivery
// started, a recipient started, a provider tried, the recipient delivered and
// the message sent: seven lines for a one-recipient message, 8% of the
// gateway's CPU end to end. The progress lines are Debug now; the delivery
// events already record what they said.
func TestADeliveredRecipientCostsOneInfoLine(t *testing.T) {
	h := &countingHandler{level: slog.LevelInfo}
	previous := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const recipients = 3
	harness := newOutcomeHarness(t, "a@example.org", "b@example.org", "c@example.org")
	if row := harness.pass(); row != nil {
		t.Fatalf("the message was not delivered: %+v", row)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.kept) > recipients {
		t.Fatalf("delivering to %d recipients logged %d Info lines, want at most %d: %q",
			recipients, len(h.kept), recipients, h.kept)
	}
}
