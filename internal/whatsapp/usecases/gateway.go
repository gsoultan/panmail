package usecases

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// allowedHosts are the gateways a provider's base URL may name. Anything
// else would let a tenant point Panmail's signed requests at any host.
var allowedHosts = []string{"mekari.com", "qontak.com"}

// Gateway hands out a Qontak client per provider, rebuilt when the provider
// changes. The clients share one HTTP client and its connections.
type Gateway struct {
	http       *http.Client
	extra      []qontak.Option
	anyBaseURL bool
	mu         sync.Mutex
	clients    map[string]gatewayEntry
}

type gatewayEntry struct {
	updatedAt time.Time
	client    *qontak.Client
	err       error
}

// NewGateway builds a gateway for Mekari's endpoints.
func NewGateway() *Gateway {
	return &Gateway{
		http:    &http.Client{Timeout: 30 * time.Second},
		clients: map[string]gatewayEntry{},
	}
}

// NewTestGateway builds a gateway that accepts any base URL over plain
// http, for a fake Qontak in tests.
func NewTestGateway(h *http.Client) *Gateway {
	return &Gateway{
		http: h, extra: []qontak.Option{qontak.WithInsecureHTTP()},
		anyBaseURL: true, clients: map[string]gatewayEntry{},
	}
}

// CheckBaseURL refuses a base URL outside Mekari's and Qontak's domains.
func (g *Gateway) CheckBaseURL(raw string) error {
	if raw == "" || g.anyBaseURL {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Port() != "" {
		return invalid("base_url must be an https URL of Mekari's API, such as https://api.mekari.com/qontak/chat/v1")
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range allowedHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return nil
		}
	}
	return invalid("base_url must be on mekari.com or qontak.com")
}

// Draft builds a client for credentials not stored yet.
func (g *Gateway) Draft(clientID, secret, baseURL string) (*qontak.Client, error) {
	if err := g.CheckBaseURL(baseURL); err != nil {
		return nil, err
	}
	opts := append([]qontak.Option{qontak.WithHTTPClient(g.http), qontak.WithUserAgent("panmail")}, g.extra...)
	if baseURL != "" {
		opts = append(opts, qontak.WithBaseURL(baseURL))
	}
	c, err := qontak.New(clientID, secret, opts...)
	if err != nil {
		return nil, invalid("%s", strings.TrimPrefix(err.Error(), "qontak: "))
	}
	return c, nil
}

// Client returns the provider's client. p must carry its secret.
func (g *Gateway) Client(p *entities.Provider) (*qontak.Client, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.clients[p.ID]; ok && e.updatedAt.Equal(p.UpdatedAt) {
		return e.client, e.err
	}
	c, err := g.Draft(p.ClientID, p.ClientSecret, p.BaseURL)
	g.clients[p.ID] = gatewayEntry{updatedAt: p.UpdatedAt, client: c, err: err}
	return c, err
}

// Forget drops a provider's client.
func (g *Gateway) Forget(providerID string) {
	g.mu.Lock()
	delete(g.clients, providerID)
	g.mu.Unlock()
}
