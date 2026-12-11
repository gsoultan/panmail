package fcm_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/fcm/fcmtest"
)

func TestParseCredentials(t *testing.T) {
	raw := fcmtest.ServiceAccount(t, "demo-app")
	c, err := fcm.ParseCredentials(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.ProjectID != "demo-app" || c.KeyID != "kid-1" || !strings.HasPrefix(c.ClientEmail, "push@") {
		t.Errorf("got %+v", c)
	}
	for _, bad := range []string{
		"", "{", `{"type":"authorized_user"}`,
		strings.Replace(raw, `"demo-app"`, `"demo/../x"`, 1),
		strings.Repeat(" ", 17<<10),
	} {
		if _, err := fcm.ParseCredentials(bad); err == nil {
			t.Errorf("accepted %.40q", bad)
		}
	}
}

func TestTokenSourceCachesAndIgnoresKeyFileTokenURI(t *testing.T) {
	srv := fcmtest.NewServer(t)
	creds, err := fcm.ParseCredentials(fcmtest.ServiceAccount(t, "demo-app"))
	if err != nil {
		t.Fatal(err)
	}
	ts := fcm.NewTokenSource(creds, srv.Client(), srv.TokenURL())
	for range 3 {
		tok, err := ts.Token(context.Background())
		if err != nil || tok != "tok-1" {
			t.Fatalf("Token = %q, %v", tok, err)
		}
	}
	if n := srv.Tokens.Load(); n != 1 {
		t.Errorf("token endpoint called %d times, want 1", n)
	}
	ts.Invalidate()
	if _, err := ts.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := srv.Tokens.Load(); n != 2 {
		t.Errorf("after Invalidate, token endpoint called %d times, want 2", n)
	}

	srv.TokenStatus.Store(400)
	ts.Invalidate()
	_, err = ts.Token(context.Background())
	if !fcm.IsAuthError(err) || !strings.Contains(err.Error(), "Invalid JWT Signature") {
		t.Errorf("refused token = %v, want an AuthError with Google's reason", err)
	}
}

func TestClientSendReadsBoundedAndReusesConnections(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects/big-app/messages:send" {
			_, _ = io.WriteString(w, strings.Repeat("x", 1<<20))
			return
		}
		if r.URL.Path != "/v1/projects/demo-app/messages:send" || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"name":"projects/demo-app/messages/1"}`)
	}))
	defer srv.Close()

	c := fcm.NewClient(srv.Client(), srv.URL)
	resp, err := c.Send(context.Background(), "tok", "demo-app", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || !strings.Contains(string(resp.Body), "messages/1") {
		t.Errorf("resp = %d %s", resp.Status, resp.Body)
	}
	resp.Release()
	if resp.Body != nil {
		t.Error("Release left the body")
	}

	big := fcm.NewClient(srv.Client(), srv.URL)
	resp, err = big.Send(context.Background(), "tok", "big-app", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || len(resp.Body) == 0 || len(resp.Body) > 8<<10 {
		t.Errorf("read %d bytes of a huge answer", len(resp.Body))
	}
	resp.Release()
}

func TestClientSendTransportError(t *testing.T) {
	c := fcm.NewClient(&http.Client{Timeout: 200 * time.Millisecond}, "http://127.0.0.1:1")
	_, err := c.Send(context.Background(), "tok", "p", []byte(`{}`))
	if !errors.Is(err, fcm.ErrTransport) {
		t.Errorf("err = %v, want ErrTransport", err)
	}
}
