package usecases

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// allowedHosts are the gateways a Qontak provider's base URL may name.
// Anything else would let a tenant point Panmail's signed requests at any
// host.
var allowedHosts = []string{"mekari.com", "qontak.com"}

// Gateway hands out a driver per provider, rebuilt when the provider
// changes. The drivers share one HTTP client and its connections.
type Gateway struct {
	http       *http.Client
	media      *http.Client
	extra      []qontak.Option
	anyBaseURL bool
	mu         sync.Mutex
	drivers    map[string]gatewayEntry
}

type gatewayEntry struct {
	updatedAt time.Time
	driver    channels.Driver
	err       error
}

// NewGateway builds a gateway for the providers' real endpoints.
func NewGateway() *Gateway {
	return &Gateway{
		http:    responses.CaptureClient(&http.Client{Timeout: 30 * time.Second}),
		media:   newMediaClient(),
		drivers: map[string]gatewayEntry{},
	}
}

// NewTestGateway builds a gateway that accepts any base URL over plain
// http, for a fake API in tests. A Meta or Twilio provider's base URL then
// stands in for the API's address.
func NewTestGateway(h *http.Client) *Gateway {
	return &Gateway{
		http: responses.CaptureClient(h), media: h, extra: []qontak.Option{qontak.WithInsecureHTTP()},
		anyBaseURL: true, drivers: map[string]gatewayEntry{},
	}
}

// CheckBaseURL refuses a base URL the kind does not take: Qontak's must be
// on Mekari's or Qontak's domains, and Meta and Twilio take none.
func (g *Gateway) CheckBaseURL(kind entities.Kind, raw string) error {
	if raw == "" || g.anyBaseURL {
		return nil
	}
	if kind.Or0() != entities.KindQontak {
		return invalid("base_url is for Qontak providers only; leave it empty")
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

// Draft builds a driver for credentials not stored yet.
func (g *Gateway) Draft(c Credentials) (channels.Driver, error) {
	if err := g.CheckBaseURL(c.Kind, c.BaseURL); err != nil {
		return nil, err
	}
	switch c.Kind.Or0() {
	case entities.KindMeta:
		base := channels.MetaBaseURL
		if g.anyBaseURL && c.BaseURL != "" {
			base = c.BaseURL
		}
		d, err := channels.NewMeta(g.http, base, c.ClientID, c.ClientSecret)
		if err != nil {
			return nil, invalid("%s", err.Error())
		}
		return d, nil
	case entities.KindTwilio:
		base, content := channels.TwilioBaseURL, channels.TwilioContentBaseURL
		if g.anyBaseURL && c.BaseURL != "" {
			base, content = c.BaseURL, c.BaseURL
		}
		d, err := channels.NewTwilio(g.http, base, content, c.ClientID, c.ClientSecret)
		if err != nil {
			return nil, invalid("%s", err.Error())
		}
		return d, nil
	}
	opts := append([]qontak.Option{qontak.WithHTTPClient(g.http), qontak.WithUserAgent("panmail")}, g.extra...)
	if c.BaseURL != "" {
		opts = append(opts, qontak.WithBaseURL(c.BaseURL))
	}
	cl, err := qontak.New(c.ClientID, c.ClientSecret, opts...)
	if err != nil {
		return nil, invalid("%s", strings.TrimPrefix(err.Error(), "qontak: "))
	}
	return channels.NewQontak(cl), nil
}

// Driver returns the provider's driver. p must carry its secret.
func (g *Gateway) Driver(p *entities.Provider) (channels.Driver, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.drivers[p.ID]; ok && e.updatedAt.Equal(p.UpdatedAt) {
		return e.driver, e.err
	}
	d, err := g.Draft(credentialsOf(p))
	g.drivers[p.ID] = gatewayEntry{updatedAt: p.UpdatedAt, driver: d, err: err}
	return d, err
}

// Client returns a Qontak provider's client, for what only Qontak does:
// broadcasts, webhook registration and room read marks. Another kind
// answers nil.
func (g *Gateway) Client(p *entities.Provider) (*qontak.Client, error) {
	d, err := g.Driver(p)
	if err != nil {
		return nil, err
	}
	if q, ok := d.(*channels.Qontak); ok {
		return q.C, nil
	}
	return nil, nil
}

func credentialsOf(p *entities.Provider) Credentials {
	return Credentials{Kind: p.Kind.Or0(), ClientID: p.ClientID, ClientSecret: p.ClientSecret, BaseURL: p.BaseURL}
}

// Forget drops a provider's driver.
func (g *Gateway) Forget(providerID string) {
	g.mu.Lock()
	delete(g.drivers, providerID)
	g.mu.Unlock()
}
