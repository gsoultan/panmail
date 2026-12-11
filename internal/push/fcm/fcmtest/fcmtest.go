// Package fcmtest is a fake Google: a token endpoint and an FCM send
// endpoint, and a service account that signs for them. For tests only.
package fcmtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// ServiceAccount returns a service account key file for projectID, with a
// fresh RSA key.
func ServiceAccount(t testing.TB, projectID string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     projectID,
		"private_key_id": "kid-1",
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   "push@" + projectID + ".iam.gserviceaccount.com",
		"token_uri":      "https://evil.example/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Request is one send FCM received.
type Request struct {
	Path string
	Auth string
	Body map[string]any
}

// Reply is what the fake answers a send with.
type Reply struct {
	Status     int
	Body       string
	RetryAfter string
}

// Accepted is FCM's success answer.
func Accepted() Reply {
	return Reply{Status: 200, Body: `{"name":"projects/p/messages/0:123%abc"}`}
}

// Error is an FCM error answer with an FCM errorCode.
func Error(status int, grpcStatus, errorCode, message string) Reply {
	return Reply{Status: status, Body: `{"error":{"code":` + itoa(status) + `,"message":"` + message +
		`","status":"` + grpcStatus + `","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"` +
		errorCode + `"}]}}`}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Server is the fake.
type Server struct {
	*httptest.Server
	// Respond decides each send's answer; Accepted when nil.
	Respond func(r Request) Reply
	// TokenStatus, when not 0 or 200, makes the token endpoint refuse.
	TokenStatus atomic.Int32
	Tokens      atomic.Int32

	mu   sync.Mutex
	reqs []Request
}

// NewServer starts a fake Google, closed when the test ends.
func NewServer(t testing.TB) *Server {
	s := &Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

// TokenURL is the fake token endpoint.
func (s *Server) TokenURL() string { return s.URL + "/token" }

// Requests returns the sends received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/token" {
		s.Tokens.Add(1)
		if st := s.TokenStatus.Load(); st != 0 && st != 200 {
			w.WriteHeader(int(st))
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`)
			return
		}
		if !strings.Contains(string(raw), "assertion=") {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"tok-1","expires_in":3600,"token_type":"Bearer"}`)
		return
	}
	req := Request{Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
	_ = json.Unmarshal(raw, &req.Body)
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	reply := Accepted()
	if s.Respond != nil {
		reply = s.Respond(req)
	}
	if reply.RetryAfter != "" {
		w.Header().Set("Retry-After", reply.RetryAfter)
	}
	w.WriteHeader(reply.Status)
	_, _ = io.WriteString(w, reply.Body)
}

// Token is the device token a request was addressed to, or "".
func (r Request) Token() string {
	m, _ := r.Body["message"].(map[string]any)
	t, _ := m["token"].(string)
	return t
}

// ValidateOnly reports whether the request was a dry run.
func (r Request) ValidateOnly() bool {
	v, _ := r.Body["validate_only"].(bool)
	return v
}
