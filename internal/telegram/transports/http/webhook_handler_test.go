package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/telegram/usecases"
)

type receiver struct {
	botID, secret string
	answer        []byte
	err           error
}

func (r *receiver) HandleWebhook(_ context.Context, botID, secret string, _ []byte) ([]byte, error) {
	r.botID, r.secret = botID, secret
	return r.answer, r.err
}

func serve(rc *receiver, method, path, secret string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(`{"update_id":1}`))
	if secret != "" {
		req.Header.Set(usecases.SecretHeader, secret)
	}
	w := httptest.NewRecorder()
	NewWebhookHandler(rc).ServeHTTP(w, req)
	return w
}

func TestTheHandler(t *testing.T) {
	rc := &receiver{answer: []byte(`{"method":"answerCallbackQuery","callback_query_id":"1"}`)}
	w := serve(rc, http.MethodPost, "/hooks/telegram/bot-1", "s3cret")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || !strings.Contains(w.Body.String(), "answerCallbackQuery") {
		t.Errorf("answer = %d %q", w.Code, w.Body.String())
	}
	if rc.botID != "bot-1" || rc.secret != "s3cret" {
		t.Errorf("receiver got %q %q", rc.botID, rc.secret)
	}
	for name, tc := range map[string]struct {
		method, path, secret string
		err                  error
		want                 int
	}{
		"GET":             {http.MethodGet, "/hooks/telegram/bot-1", "s", nil, http.StatusMethodNotAllowed},
		"no secret":       {http.MethodPost, "/hooks/telegram/bot-1", "", nil, http.StatusNotFound},
		"deeper path":     {http.MethodPost, "/hooks/telegram/bot-1/x", "s", nil, http.StatusNotFound},
		"refused":         {http.MethodPost, "/hooks/telegram/bot-1", "s", usecases.ErrWebhookRefused, http.StatusNotFound},
		"database down":   {http.MethodPost, "/hooks/telegram/bot-1", "s", errors.New("down"), http.StatusServiceUnavailable},
		"unreadable body": {http.MethodPost, "/hooks/telegram/bot-1", "s", &usecases.InvalidError{Err: errors.New("bad")}, http.StatusOK},
	} {
		if w := serve(&receiver{err: tc.err}, tc.method, tc.path, tc.secret); w.Code != tc.want {
			t.Errorf("%s: %d, want %d", name, w.Code, tc.want)
		}
	}
}
