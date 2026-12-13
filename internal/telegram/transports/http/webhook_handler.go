// Package http takes the Telegram bots' webhook calls at
// /hooks/telegram/{bot_id}, each carrying the bot's secret in the
// X-Telegram-Bot-Api-Secret-Token header.
package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/telegram/usecases"
)

// Receiver is what the handler asks of the inbox usecase.
type Receiver interface {
	HandleWebhook(ctx context.Context, botID, secret string, body []byte) ([]byte, error)
}

// handleTimeout bounds the handling of one update. Telegram waits longer,
// but holds the bot's next updates while it waits.
const handleTimeout = 8 * time.Second

// MaxPayloadBytes bounds a webhook body: one update, with room for a long
// message and its reply.
const MaxPayloadBytes = 1 << 20

// WebhookHandler serves Telegram's calls.
type WebhookHandler struct {
	receiver Receiver
}

// NewWebhookHandler builds the handler.
func NewWebhookHandler(r Receiver) *WebhookHandler {
	return &WebhookHandler{receiver: r}
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	botID, ok := strings.CutPrefix(r.URL.Path, usecases.WebhookPath)
	secret := r.Header.Get(usecases.SecretHeader)
	if !ok || botID == "" || strings.Contains(botID, "/") || secret == "" {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxPayloadBytes+1))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	if len(body) > MaxPayloadBytes {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), handleTimeout)
	defer cancel()
	answer, err := h.receiver.HandleWebhook(ctx, botID, secret, body)
	var inv *usecases.InvalidError
	switch {
	case err == nil:
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if len(answer) > 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(answer)
			return
		}
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, usecases.ErrWebhookRefused):
		// The same answer as an unknown path: nothing to learn by probing.
		http.NotFound(w, r)
	case errors.As(err, &inv):
		// An update this gateway cannot read would be offered again and
		// again; it is dropped.
		slog.Warn("telegram: dropped an unreadable update", "bot_id", botID, "error", err)
		w.WriteHeader(http.StatusOK)
	default:
		slog.Error("telegram: webhook failed", "bot_id", botID, "error", err)
		// Telegram offers the update again, and its handling is idempotent.
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}
}
