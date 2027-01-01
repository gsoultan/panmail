// Package usecases sends pushes through FCM, runs the delivery queue, and
// answers the push API.
package usecases

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
)

// HealthTopic is the topic a health probe addresses. The probe is
// validate_only, so FCM checks the credentials and the project and sends
// nothing to anyone.
const HealthTopic = "panmail-health"

// maxErrorText bounds the FCM explanation kept on a delivery.
const maxErrorText = 300

// Result is one attempt's answer, copied out of FCM's buffer.
type Result struct {
	Verdict      fcm.Verdict
	HTTPStatus   int
	FCMMessageID string
	ErrorText    string
	// Body is FCM's answer as it came; empty when FCM was not reached.
	Body string
}

// Sender is the gateway as the worker and the usecases use it: one call to
// FCM for one request body. Tests replace it.
type Sender interface {
	Send(ctx context.Context, p *entities.Provider, body []byte) Result
	Forget(providerID string)
}

// Gateway sends to FCM for any provider. It keeps one OAuth token source per
// provider, rebuilt when the provider changes, so a token is minted about
// once an hour per provider rather than once per send.
type Gateway struct {
	client   *fcm.Client
	http     *http.Client
	tokenURL string

	mu    sync.Mutex
	conns map[string]*providerConn
}

type providerConn struct {
	updatedAt time.Time
	projectID string
	tokens    *fcm.TokenSource
	err       error
}

// NewGateway builds a gateway that talks to Google.
func NewGateway() *Gateway {
	h := fcm.NewHTTPClient()
	return NewGatewayWith(h, fcm.GoogleFCMBase, fcm.GoogleTokenURL)
}

// NewGatewayWith builds a gateway against other endpoints, for tests.
func NewGatewayWith(h *http.Client, fcmBase, tokenURL string) *Gateway {
	return &Gateway{
		client:   fcm.NewClient(h, fcmBase),
		http:     h,
		tokenURL: tokenURL,
		conns:    map[string]*providerConn{},
	}
}

// Forget drops what the gateway holds for a provider: call it when the
// provider is deleted.
func (g *Gateway) Forget(providerID string) {
	g.mu.Lock()
	delete(g.conns, providerID)
	g.mu.Unlock()
}

func (g *Gateway) conn(p *entities.Provider) *providerConn {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.conns[p.ID]
	if c != nil && c.updatedAt.Equal(p.UpdatedAt) {
		return c
	}
	c = &providerConn{updatedAt: p.UpdatedAt}
	creds, err := fcm.ParseCredentials(p.ServiceAccountJSON)
	if err != nil {
		c.err = err
	} else {
		c.projectID = creds.ProjectID
		c.tokens = fcm.NewTokenSource(creds, g.http, g.tokenURL)
	}
	g.conns[p.ID] = c
	return c
}

// Send makes one call and classifies the answer. It never returns an error:
// a failure to reach FCM, or to get a token, is itself a verdict.
func (g *Gateway) Send(ctx context.Context, p *entities.Provider, body []byte) Result {
	c := g.conn(p)
	if c.err != nil {
		return Result{
			Verdict:   fcm.Verdict{Outcome: entities.OutcomeProviderError, Code: entities.CodeUnauthenticated, CredentialError: true},
			ErrorText: clip(c.err.Error()),
		}
	}
	tok, err := c.tokens.Token(ctx)
	if err != nil {
		if fcm.IsAuthError(err) {
			return Result{
				Verdict:   fcm.Verdict{Outcome: entities.OutcomeRetrying, Code: entities.CodeUnauthenticated, CredentialError: true},
				ErrorText: clip(err.Error()),
			}
		}
		return Result{
			Verdict:   fcm.Verdict{Outcome: entities.OutcomeRetrying, Code: entities.CodeNetwork},
			ErrorText: clip(err.Error()),
		}
	}

	resp, err := g.client.Send(ctx, tok, c.projectID, body)
	if err != nil {
		return Result{
			Verdict:   fcm.Verdict{Outcome: entities.OutcomeRetrying, Code: entities.CodeNetwork},
			ErrorText: clip(strings.ReplaceAll(err.Error(), "\n", ": ")),
		}
	}
	v := fcm.Classify(resp.Status, resp.Body, resp.RetryAfter)
	r := Result{Verdict: v, HTTPStatus: resp.Status, Body: string(resp.Body)}
	if v.Outcome == entities.OutcomeAccepted {
		r.FCMMessageID = string(v.MessageID)
	} else {
		r.ErrorText = clip(string(fcm.ErrorMessage(resp.Body)))
	}
	r.Verdict.MessageID = nil // it aliased the buffer released below
	resp.Release()

	if resp.Status == http.StatusUnauthorized {
		c.tokens.Invalidate()
	}
	return r
}

// clip bounds s to maxErrorText bytes on a rune boundary.
func clip(s string) string {
	if len(s) <= maxErrorText {
		return s
	}
	s = s[:maxErrorText]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// probeBody is the validate_only request a health probe sends.
var probeBody = func() []byte {
	payload, err := fcm.Build(fcm.Content{Data: map[string]string{"panmail": "health"}})
	if err != nil {
		panic(err)
	}
	return fcm.NewTemplate(entities.TargetTopic, payload).Append(nil, HealthTopic, true)
}()

// Probe checks a provider end to end without sending anything.
func Probe(ctx context.Context, s Sender, p *entities.Provider) Result {
	return s.Send(ctx, p, probeBody)
}
