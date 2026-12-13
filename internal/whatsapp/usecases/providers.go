package usecases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

// Bounds on provider settings.
const (
	maxProviderName = 100
	maxClientID     = 200
	maxClientSecret = 500
	maxRatePerMin   = 6_000
)

// WebhookPath is where Qontak's webhooks arrive:
// WebhookPath + "<provider id>/<secret>".
const WebhookPath = "/hooks/whatsapp/"

// Providers manages a tenant's Qontak numbers.
type Providers struct {
	repo                repositories.Repository
	gateway             *Gateway
	worker              *Worker
	encryptionAvailable bool
	// publicURL is this gateway's public base URL, from the system settings.
	publicURL func() string
	now       func() time.Time
	newID     func() string
}

// NewProviders builds the usecase. publicURL may return "" until an
// administrator sets it.
func NewProviders(repo repositories.Repository, gateway *Gateway, worker *Worker, encryptionAvailable bool, publicURL func() string) *Providers {
	return &Providers{
		repo: repo, gateway: gateway, worker: worker, encryptionAvailable: encryptionAvailable,
		publicURL: publicURL, now: time.Now, newID: func() string { return uuid.New().String() },
	}
}

// Number is a WhatsApp number a set of credentials can send from.
type Number struct {
	ChannelIntegrationID string
	PhoneNumber          string
	AccountName          string
	Cloud                bool
}

// Credentials are Mekari API credentials to try before they are saved.
type Credentials struct {
	ClientID     string
	ClientSecret string
	BaseURL      string
}

// Discover lists the WhatsApp numbers of a stored provider's organization
// (providerID) or of credentials not saved yet.
func (u *Providers) Discover(ctx context.Context, tenantID, providerID string, creds Credentials) ([]Number, error) {
	var (
		c   *qontak.Client
		err error
	)
	if providerID != "" {
		p, err := u.withSecret(ctx, tenantID, providerID)
		if err != nil {
			return nil, err
		}
		if c, err = u.gateway.Client(p); err != nil {
			return nil, err
		}
	} else {
		if creds.ClientID == "" || creds.ClientSecret == "" {
			return nil, invalid("give a provider_id, or a client_id and client_secret")
		}
		if c, err = u.gateway.Draft(strings.TrimSpace(creds.ClientID), creds.ClientSecret, strings.TrimSpace(creds.BaseURL)); err != nil {
			return nil, err
		}
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	list, err := c.ListWhatsAppIntegrations(ctx)
	if err != nil {
		return nil, &QontakError{Err: err}
	}
	out := make([]Number, len(list))
	for i, in := range list {
		out[i] = numberOf(in)
	}
	return out, nil
}

func numberOf(in qontak.Integration) Number {
	return Number{
		ChannelIntegrationID: in.ID, PhoneNumber: Digits(in.Settings.ServerWaID),
		AccountName: in.Settings.AccountName, Cloud: in.Cloud(),
	}
}

// List returns the tenant's providers, without their secrets.
func (u *Providers) List(ctx context.Context, tenantID string) ([]*entities.Provider, error) {
	return u.repo.ListProviders(ctx, tenantID)
}

// Get returns one provider, without its secret.
func (u *Providers) Get(ctx context.Context, tenantID, id string) (*entities.Provider, error) {
	p, err := u.repo.GetProvider(ctx, tenantID, id, false)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	return p, nil
}

func (u *Providers) withSecret(ctx context.Context, tenantID, id string) (*entities.Provider, error) {
	p, err := u.repo.GetProvider(ctx, tenantID, id, true)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	return p, nil
}

// normalise checks and trims the settings an administrator edits.
func (u *Providers) normalise(p *entities.Provider) error {
	p.Name = strings.TrimSpace(p.Name)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.ChannelIntegrationID = strings.TrimSpace(p.ChannelIntegrationID)
	switch {
	case p.Name == "" || utf8.RuneCountInString(p.Name) > maxProviderName || !utf8.ValidString(p.Name):
		return invalid("name is required and must be at most %d characters", maxProviderName)
	case p.ClientID == "" || len(p.ClientID) > maxClientID:
		return invalid("client_id is required")
	case len(p.ClientSecret) > maxClientSecret:
		return invalid("client_secret is too long")
	case p.ChannelIntegrationID == "":
		return invalid("channel_integration_id is required: pick the WhatsApp number to send from")
	case p.RateLimitPerMinute < 0 || p.RateLimitPerMinute > maxRatePerMin:
		return invalid("rate_limit_per_minute must be between 0 (Qontak's 100) and %d", maxRatePerMin)
	}
	return u.gateway.CheckBaseURL(p.BaseURL)
}

// lookUp asks Qontak for the provider's number and fills in what it says.
// It is how credentials are checked.
func (u *Providers) lookUp(ctx context.Context, p *entities.Provider) error {
	c, err := u.gateway.Draft(p.ClientID, p.ClientSecret, p.BaseURL)
	if err != nil {
		return err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	in, err := c.GetIntegration(ctx, p.ChannelIntegrationID)
	if err != nil {
		return &InvalidError{Err: &QontakError{Err: err}}
	}
	if !in.IsWhatsApp() {
		return invalid("channel integration %s is %q, not a WhatsApp number", in.ID, in.TargetChannel)
	}
	n := numberOf(in)
	p.PhoneNumber, p.AccountName, p.Cloud = n.PhoneNumber, n.AccountName, n.Cloud
	return nil
}

// Create checks the credentials and the number with Qontak and stores the
// provider.
func (u *Providers) Create(ctx context.Context, tenantID string, in *entities.Provider) (*entities.Provider, error) {
	if !u.encryptionAvailable {
		return nil, ErrEncryptionUnavailable
	}
	p := *in
	p.ID, p.TenantID = u.newID(), tenantID
	if err := u.normalise(&p); err != nil {
		return nil, err
	}
	if p.ClientSecret == "" {
		return nil, invalid("client_secret is required")
	}
	if err := u.lookUp(ctx, &p); err != nil {
		return nil, err
	}
	now := u.now().UTC()
	p.Health, p.HealthSince, p.HealthNote = entities.HealthHealthy, now, ""
	p.WebhookSecretHash, p.WebhookBaseURL, p.WebhookConnectedAt = "", "", time.Time{}
	p.CreatedAt, p.UpdatedAt = now, now
	if err := u.repo.CreateProvider(ctx, &p); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return nil, &InvalidError{Err: err}
		}
		return nil, err
	}
	p.ClientSecret = ""
	return &p, nil
}

// Update changes a provider. An empty secret keeps the stored one. A change
// of credentials, gateway or number is checked with Qontak first.
func (u *Providers) Update(ctx context.Context, tenantID string, in *entities.Provider) (*entities.Provider, error) {
	cur, err := u.withSecret(ctx, tenantID, in.ID)
	if err != nil {
		return nil, err
	}
	p := *in
	p.TenantID = tenantID
	if err := u.normalise(&p); err != nil {
		return nil, err
	}
	if p.ClientSecret != "" && !u.encryptionAvailable {
		return nil, ErrEncryptionUnavailable
	}
	changed := p.ClientSecret != "" || p.ClientID != cur.ClientID || p.BaseURL != cur.BaseURL ||
		p.ChannelIntegrationID != cur.ChannelIntegrationID
	if changed {
		check := p
		if check.ClientSecret == "" {
			check.ClientSecret = cur.ClientSecret
		}
		if err := u.lookUp(ctx, &check); err != nil {
			return nil, err
		}
		p.PhoneNumber, p.AccountName, p.Cloud = check.PhoneNumber, check.AccountName, check.Cloud
	} else {
		p.PhoneNumber, p.AccountName, p.Cloud = cur.PhoneNumber, cur.AccountName, cur.Cloud
	}
	p.WebhookSecretHash, p.WebhookBaseURL, p.WebhookConnectedAt = cur.WebhookSecretHash, cur.WebhookBaseURL, cur.WebhookConnectedAt
	p.Health, p.HealthSince, p.HealthNote = cur.Health, cur.HealthSince, cur.HealthNote
	p.CreatedAt, p.UpdatedAt = cur.CreatedAt, u.now().UTC()
	if err := u.repo.UpdateProvider(ctx, &p); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return nil, &InvalidError{Err: err}
		}
		return nil, err
	}
	u.forget(p.ID)
	if changed && cur.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.markHealthy(ctx, &p)
		p.Health, p.HealthSince, p.HealthNote = entities.HealthHealthy, p.UpdatedAt, ""
	}
	p.ClientSecret = ""
	return &p, nil
}

func (u *Providers) forget(id string) {
	u.gateway.Forget(id)
	if u.worker != nil {
		u.worker.ForgetProvider(id)
	}
}

// Delete removes a provider with its templates and inbox. Its sends stay
// until pruned; deliveries still queued for it fail when the worker reaches
// them.
func (u *Providers) Delete(ctx context.Context, tenantID, id string) error {
	ok, err := u.repo.DeleteProvider(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrProviderNotFound
	}
	u.forget(id)
	return nil
}

// VerifyResult is what a verification found.
type VerifyResult struct {
	OK       bool
	Message  string
	Provider *entities.Provider
}

// Verify asks Qontak for the provider's number. A provider that passes is
// marked healthy and its waiting sends resume.
func (u *Providers) Verify(ctx context.Context, tenantID, id string) (*VerifyResult, error) {
	p, err := u.withSecret(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	check := *p
	if err := u.lookUp(ctx, &check); err != nil {
		var inv *InvalidError
		if errors.As(err, &inv) {
			p.ClientSecret = ""
			return &VerifyResult{Message: inv.Error(), Provider: p}, nil
		}
		return nil, err
	}
	if p.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.markHealthy(ctx, p)
		p.Health, p.HealthSince, p.HealthNote = entities.HealthHealthy, u.now().UTC(), ""
	}
	p.ClientSecret = ""
	return &VerifyResult{OK: true, Message: "Qontak accepted these credentials for " + check.PhoneNumber + ".", Provider: p}, nil
}

// ConnectWebhooks points the organization's Qontak webhooks at this
// gateway, under a new secret. Qontak calls the URL once to check it, so
// the gateway must be reachable at its public URL.
func (u *Providers) ConnectWebhooks(ctx context.Context, tenantID, id string) (*entities.Provider, error) {
	p, err := u.withSecret(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(u.publicURL()), "/")
	if bu, err := url.Parse(base); base == "" || err != nil || bu.Host == "" ||
		(bu.Scheme != "https" && !u.gateway.anyBaseURL) {
		return nil, ErrNoPublicURL
	}
	secret, err := newSecret()
	if err != nil {
		return nil, err
	}
	hook := base + WebhookPath + p.ID + "/" + secret
	c, err := u.gateway.Client(p)
	if err != nil {
		return nil, err
	}
	// The hash is stored first: Qontak checks the URL while it is being set.
	// A failure below leaves the old URL in Qontak with a secret Panmail no
	// longer accepts, until the administrator connects again.
	now := u.now().UTC()
	if err := u.repo.SetWebhook(ctx, tenantID, p.ID, HashSecret(secret), base, time.Time{}); err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	if _, err := c.SetMessageInteractions(cctx, qontak.MessageInteractions{
		ReceiveMessageFromAgent: true, ReceiveMessageFromCustomer: true,
		BroadcastLogStatus: true, StatusMessage: true, URL: hook,
	}); err != nil {
		return nil, &QontakError{Err: err}
	}
	if _, err := c.SetWABAInteractions(cctx, true, hook); err != nil {
		return nil, &QontakError{Err: err}
	}
	if err := u.repo.SetWebhook(ctx, tenantID, p.ID, HashSecret(secret), base, now); err != nil {
		return nil, err
	}
	p.WebhookSecretHash, p.WebhookBaseURL, p.WebhookConnectedAt = HashSecret(secret), base, now
	p.ClientSecret = ""
	return p, nil
}

// newSecret is a webhook secret: 32 random bytes, hex.
func newSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// HashSecret is what is stored of a webhook secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
