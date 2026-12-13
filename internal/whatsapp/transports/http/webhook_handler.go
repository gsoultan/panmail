// Package http takes Qontak's webhook calls at
// /hooks/whatsapp/{provider_id}/{secret}.
package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gsoultan/qontak-sdk/event"

	"github.com/gsoultan/panmail/internal/whatsapp/usecases"
)

// Receiver is what the handler asks of the inbox usecase.
type Receiver interface {
	HandleWebhook(ctx context.Context, providerID, secret string, body []byte) error
}

// handleTimeout keeps an answer inside the five seconds Qontak waits.
const handleTimeout = 4 * time.Second

// WebhookHandler serves Qontak's calls.
type WebhookHandler struct {
	receiver Receiver
}

// NewWebhookHandler builds the handler.
func NewWebhookHandler(r Receiver) *WebhookHandler {
	return &WebhookHandler{receiver: r}
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, usecases.WebhookPath)
	providerID, secret, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 || providerID == "" || secret == "" || strings.Contains(secret, "/") {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, event.MaxPayloadBytes+1))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	if len(body) > event.MaxPayloadBytes {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), handleTimeout)
	defer cancel()
	switch err := h.receiver.HandleWebhook(ctx, providerID, secret, body); {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, usecases.ErrWebhookRefused):
		// The same answer as an unknown path: nothing to learn by probing.
		http.NotFound(w, r)
	default:
		slog.Error("whatsapp: webhook failed", "provider_id", providerID, "error", err)
		// Qontak calls again on an error, and the handling is idempotent.
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}
}
