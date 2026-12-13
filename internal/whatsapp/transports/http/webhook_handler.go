// Package http takes the WhatsApp providers' webhook calls at
// /hooks/whatsapp/{provider_id}/{secret}: Qontak's and Meta's JSON, Meta's
// GET handshake, and Twilio's form posts.
package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/whatsapp/usecases"
)

// Receiver is what the handler asks of the inbox usecase.
type Receiver interface {
	HandleWebhook(ctx context.Context, providerID, secret string, call usecases.WebhookCall) (string, error)
}

// handleTimeout keeps an answer inside the five seconds Qontak waits, and
// well inside Meta's and Twilio's.
const handleTimeout = 4 * time.Second

// MaxPayloadBytes bounds a webhook body. Meta batches up to a thousand
// updates in one call; 4 MiB is ample for that and for Qontak's.
const MaxPayloadBytes = 4 << 20

// WebhookHandler serves the providers' calls.
type WebhookHandler struct {
	receiver Receiver
}

// NewWebhookHandler builds the handler.
func NewWebhookHandler(r Receiver) *WebhookHandler {
	return &WebhookHandler{receiver: r}
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, usecases.WebhookPath)
	providerID, secret, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 || providerID == "" || secret == "" || strings.Contains(secret, "/") {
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
	answer, err := h.receiver.HandleWebhook(ctx, providerID, secret, usecases.WebhookCall{
		Method: r.Method, RequestURI: r.URL.RequestURI(), Header: r.Header, Query: r.URL.Query(), Body: body,
	})
	switch {
	case err == nil:
		writeAnswer(w, r, answer)
	case errors.Is(err, usecases.ErrWebhookRefused):
		// The same answer as an unknown path: nothing to learn by probing.
		http.NotFound(w, r)
	default:
		slog.Error("whatsapp: webhook failed", "provider_id", providerID, "error", err)
		// The providers call again on an error, and the handling is
		// idempotent.
		http.Error(w, "try again", http.StatusServiceUnavailable)
	}
}

// writeAnswer answers a call that was taken: Meta's challenge as text, an
// empty TwiML document to Twilio's form posts, which asks it to send
// nothing back, and an empty 200 otherwise.
func writeAnswer(w http.ResponseWriter, r *http.Request, answer string) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if answer != "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, answer)
		return
	}
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "application/x-www-form-urlencoded" {
		w.Header().Set("Content-Type", "text/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<Response></Response>")
		return
	}
	w.WriteHeader(http.StatusOK)
}
