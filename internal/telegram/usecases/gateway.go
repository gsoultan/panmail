package usecases

import (
	"net/http"
	"sync"
	"time"

	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
)

// Gateway hands out a Bot API client per bot, rebuilt when the bot changes.
// The clients share one HTTP client and its connections.
type Gateway struct {
	http *http.Client
	base string
	// anyBaseURL lets a test gateway take a plain-http public URL.
	anyBaseURL bool

	mu      sync.Mutex
	clients map[string]gatewayEntry
}

type gatewayEntry struct {
	updatedAt time.Time
	token     string
	client    *botapi.Client
}

// NewGateway builds a gateway for Telegram's real endpoint. Uploads can be
// tens of megabytes, so a call may take a few minutes; nothing follows a
// redirect, which would carry the token-bearing request elsewhere.
func NewGateway() *Gateway {
	return &Gateway{
		http: responses.CaptureClient(&http.Client{
			Timeout: 3 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}),
		base:    botapi.BaseURL,
		clients: map[string]gatewayEntry{},
	}
}

// NewTestGateway builds a gateway that calls base instead of Telegram, and
// accepts a plain-http public URL for webhooks.
func NewTestGateway(h *http.Client, base string) *Gateway {
	return &Gateway{http: responses.CaptureClient(h), base: base, anyBaseURL: true, clients: map[string]gatewayEntry{}}
}

// Draft builds a client for a token not stored yet.
func (g *Gateway) Draft(token string) (*botapi.Client, error) {
	return botapi.New(g.http, g.base, token)
}

// Client returns the bot's client, built once per version of the bot.
func (g *Gateway) Client(b *entities.Bot) (*botapi.Client, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.clients[b.ID]; ok && e.updatedAt.Equal(b.UpdatedAt) && e.token == b.Token {
		return e.client, nil
	}
	c, err := botapi.New(g.http, g.base, b.Token)
	if err != nil {
		return nil, err
	}
	g.clients[b.ID] = gatewayEntry{updatedAt: b.UpdatedAt, token: b.Token, client: c}
	return c, nil
}

// Forget drops a bot's client.
func (g *Gateway) Forget(botID string) {
	g.mu.Lock()
	delete(g.clients, botID)
	g.mu.Unlock()
}
