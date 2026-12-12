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
	provider, token string
	calls           int
}

func (r *receiver) HandleWebhook(_ context.Context, providerID, secret string, _ []byte) error {
	r.calls++
	r.provider, r.token = providerID, secret
	return r.err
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
		{"get", http.MethodGet, "/hooks/whatsapp/p1/s3cret", ``, nil, http.StatusMethodNotAllowed, 0},
		{"store down asks Qontak to call again", http.MethodPost, "/hooks/whatsapp/p1/s3cret", `{}`, errors.New("db"), http.StatusServiceUnavailable, 1},
		{"too large", http.MethodPost, "/hooks/whatsapp/p1/s3cret", strings.Repeat("x", 2<<20), nil, http.StatusRequestEntityTooLarge, 0},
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
