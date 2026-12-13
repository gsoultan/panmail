package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/whatsapp/usecases"
)

type receiver struct {
	err             error
	answer          string
	provider, token string
	call            usecases.WebhookCall
	calls           int
}

func (r *receiver) HandleWebhook(_ context.Context, providerID, secret string, call usecases.WebhookCall) (string, error) {
	r.calls++
	r.provider, r.token, r.call = providerID, secret, call
	return r.answer, r.err
}

func TestWebhookHandler(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		err    error
		want   int
		calls  int
	}{
		{"accepted", http.MethodPost, "/hooks/whatsapp/p1/s3cret", `{}`, nil, http.StatusOK, 1},
		{"wrong secret looks like a missing page", http.MethodPost, "/hooks/whatsapp/p1/bad", `{}`, usecases.ErrWebhookRefused, http.StatusNotFound, 1},
		{"no secret", http.MethodPost, "/hooks/whatsapp/p1", `{}`, nil, http.StatusNotFound, 0},
		{"extra segment", http.MethodPost, "/hooks/whatsapp/p1/s/x", `{}`, nil, http.StatusNotFound, 0},
		{"get goes to the receiver, for Meta's handshake", http.MethodGet, "/hooks/whatsapp/p1/s3cret", ``, nil, http.StatusOK, 1},
		{"put", http.MethodPut, "/hooks/whatsapp/p1/s3cret", ``, nil, http.StatusMethodNotAllowed, 0},
		{"store down asks Qontak to call again", http.MethodPost, "/hooks/whatsapp/p1/s3cret", `{}`, errors.New("db"), http.StatusServiceUnavailable, 1},
		{"too large", http.MethodPost, "/hooks/whatsapp/p1/s3cret", strings.Repeat("x", 5<<20), nil, http.StatusRequestEntityTooLarge, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &receiver{err: tc.err}
			rec := httptest.NewRecorder()
			NewWebhookHandler(r).ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			if rec.Code != tc.want || r.calls != tc.calls {
				t.Fatalf("status %d after %d calls, want %d after %d", rec.Code, r.calls, tc.want, tc.calls)
			}
			if tc.calls == 1 && (r.provider != "p1" || r.token == "") {
				t.Errorf("passed %q, %q", r.provider, r.token)
			}
		})
	}
}

func TestWebhookHandlerAnswers(t *testing.T) {
	t.Run("Meta's challenge comes back as text", func(t *testing.T) {
		r := &receiver{answer: "1158201444"}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/hooks/whatsapp/p1/s3?hub.mode=subscribe&hub.challenge=1158201444", nil)
		NewWebhookHandler(r).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "1158201444" {
			t.Fatalf("got %d %q", rec.Code, rec.Body.String())
		}
		if r.call.Query.Get("hub.mode") != "subscribe" || r.call.Method != http.MethodGet {
			t.Errorf("call %+v", r.call)
		}
	})
	t.Run("Twilio gets empty TwiML and the request URI", func(t *testing.T) {
		r := &receiver{}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/hooks/whatsapp/p1/status?x=1", strings.NewReader("MessageSid=SM1"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		NewWebhookHandler(r).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<Response>") {
			t.Fatalf("got %d %q", rec.Code, rec.Body.String())
		}
		if r.call.RequestURI != "/hooks/whatsapp/p1/status?x=1" || string(r.call.Body) != "MessageSid=SM1" {
			t.Errorf("call %+v", r.call)
		}
	})
}
