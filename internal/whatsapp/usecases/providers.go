package usecases

import (
	"bytes"
	"cmp"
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

	"github.com/gsoultan/panmail/internal/whatsapp/channels"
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

// WebhookPath is where the providers' webhooks arrive:
// WebhookPath + "<provider id>/<secret>". Twilio's status callbacks come to
// WebhookPath + "<provider id>/status", signed by the auth token.
const WebhookPath = "/hooks/whatsapp/"

// StatusSegment is the last path segment of Twilio's status callbacks.
const StatusSegment = "status"

// StatusURL is where Twilio reports the status of a provider's messages,
// or "" without a public base URL.
func StatusURL(publicURL, providerID string) string {
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base == "" {
		return ""
	}
	return base + WebhookPath + providerID + "/" + StatusSegment
}

// Providers manages a tenant's WhatsApp numbers.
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

// Credentials are API credentials to try before they are saved. What
// ClientID and ClientSecret hold depends on Kind (see entities.Provider).
type Credentials struct {
	Kind         entities.Kind
	ClientID     string
	ClientSecret string
	BaseURL      string
}

// Discover lists the WhatsApp numbers of a stored provider's account
// (providerID) or of credentials not saved yet. Twilio lists none: its
// sender number is typed in.
func (u *Providers) Discover(ctx context.Context, tenantID, providerID string, creds Credentials) ([]Number, error) {
	var (
		d    channels.Driver
		kind = creds.Kind.Or0()
		err  error
	)
	if providerID != "" {
		p, err := u.withSecret(ctx, tenantID, providerID)
		if err != nil {
			return nil, err
		}
		kind = p.Kind.Or0()
		if d, err = u.gateway.Driver(p); err != nil {
			return nil, err
		}
	} else {
		if !kind.Valid() {
			return nil, invalid("kind must be QONTAK, META or TWILIO")
		}
		if creds.ClientID == "" || creds.ClientSecret == "" {
			return nil, invalid("give a provider_id, or a client_id and client_secret")
		}
		creds.ClientID, creds.BaseURL, creds.Kind = strings.TrimSpace(creds.ClientID), strings.TrimSpace(creds.BaseURL), kind
		if d, err = u.gateway.Draft(creds); err != nil {
			return nil, err
		}
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	list, err := d.Numbers(ctx)
	if errors.Is(err, channels.ErrCannotList) {
		return nil, invalid("%s", err.Error())
	}
	if err != nil {
		return nil, providerError(kind, err)
	}
	out := make([]Number, len(list))
	for i, n := range list {
		out[i] = numberOf(n)
	}
	return out, nil
}

func numberOf(n channels.Number) Number {
	return Number{ChannelIntegrationID: n.SenderID, PhoneNumber: n.PhoneNumber, AccountName: n.AccountName, Cloud: n.Cloud}
}

// providerError wraps an API's refusal with the API's name.
func providerError(kind entities.Kind, err error) error {
	return &ProviderError{API: kind.Label(), Err: err}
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

// UploadMedia stores a file on a provider that sends media only from its
// own storage (Qontak) and returns the URL to send it by.
func (u *Providers) UploadMedia(ctx context.Context, tenantID, id, fileName string, content []byte) (string, error) {
	if len(content) == 0 {
		return "", invalid("content is required")
	}
	if len(content) > maxMediaBytes {
		return "", invalid("the file is larger than WhatsApp's %d MB", maxMediaBytes>>20)
	}
	p, err := u.withSecret(ctx, tenantID, id)
	if err != nil {
		return "", err
	}
	return u.gateway.Upload(ctx, p, fileName, bytes.NewReader(content))
}

// normalise checks and trims the settings an administrator edits.
func (u *Providers) normalise(p *entities.Provider) error {
	p.Kind = p.Kind.Or0()
	p.Name = strings.TrimSpace(p.Name)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.ChannelIntegrationID = strings.TrimSpace(p.ChannelIntegrationID)
	if p.Kind == entities.KindTwilio {
		// Twilio's sender is a number; keep it the way statuses name it.
		p.ChannelIntegrationID = Digits(p.ChannelIntegrationID)
	}
	if p.Kind != entities.KindMeta {
		p.SigningSecret = ""
	}
	switch {
	case !p.Kind.Valid():
		return invalid("kind must be QONTAK, META or TWILIO")
	case len(p.SigningSecret) > maxClientSecret:
		return invalid("signing_secret is too long")
	case p.Name == "" || utf8.RuneCountInString(p.Name) > maxProviderName || !utf8.ValidString(p.Name):
		return invalid("name is required and must be at most %d characters", maxProviderName)
	case p.ClientID == "" || len(p.ClientID) > maxClientID:
		return invalid("client_id is required")
	case len(p.ClientSecret) > maxClientSecret:
		return invalid("client_secret is too long")
	case p.ChannelIntegrationID == "":
		return invalid("channel_integration_id is required: pick the WhatsApp number to send from")
	case p.RateLimitPerMinute < 0 || p.RateLimitPerMinute > maxRatePerMin:
		return invalid("rate_limit_per_minute must be between 0 (the default, 100) and %d", maxRatePerMin)
	}
	return u.gateway.CheckBaseURL(p.Kind, p.BaseURL)
}

// lookUp asks the API for the provider's number and fills in what it says.
// It is how credentials are checked.
func (u *Providers) lookUp(ctx context.Context, p *entities.Provider) error {
	d, err := u.gateway.Draft(credentialsOf(p))
	if err != nil {
		return err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	n, err := d.LookUp(ctx, p.ChannelIntegrationID)
	if err != nil {
		if isValidation(err) {
			return invalid("%s", err.Error())
		}
		return &InvalidError{Err: providerError(p.Kind, err)}
	}
	p.PhoneNumber, p.AccountName, p.Cloud = n.PhoneNumber, n.AccountName, n.Cloud
	return nil
}

// Create checks the credentials and the number with the API and stores the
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
	if p.Kind == entities.KindMeta && p.SigningSecret == "" {
		return nil, invalid("signing_secret is required: the Meta app's secret, which signs its webhooks")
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
	p.ClientSecret, p.SigningSecret = "", ""
	return &p, nil
}

// Update changes a provider. An empty secret keeps the stored one. A change
// of credentials, gateway or number is checked with the API first. The kind
// does not change: a provider of another API is a new provider.
func (u *Providers) Update(ctx context.Context, tenantID string, in *entities.Provider) (*entities.Provider, error) {
	cur, err := u.withSecret(ctx, tenantID, in.ID)
	if err != nil {
		return nil, err
	}
	p := *in
	p.TenantID = tenantID
	if p.Kind != 0 && p.Kind.Or0() != cur.Kind.Or0() {
		return nil, invalid("kind cannot change; add a new provider for %s", p.Kind.Label())
	}
	p.Kind = cur.Kind
	if err := u.normalise(&p); err != nil {
		return nil, err
	}
	if (p.ClientSecret != "" || p.SigningSecret != "") && !u.encryptionAvailable {
		return nil, ErrEncryptionUnavailable
	}
	signingChanged := p.SigningSecret != "" && p.SigningSecret != cur.SigningSecret
	if p.ClientSecret != "" || signingChanged {
		// The two secrets are sealed together: a change of one keeps the
		// other.
		p.ClientSecret = cmp.Or(p.ClientSecret, cur.ClientSecret)
		p.SigningSecret = cmp.Or(p.SigningSecret, cur.SigningSecret)
	}
	changed := (p.ClientSecret != "" && p.ClientSecret != cur.ClientSecret) || p.ClientID != cur.ClientID ||
		p.BaseURL != cur.BaseURL || p.ChannelIntegrationID != cur.ChannelIntegrationID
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
	p.ClientSecret, p.SigningSecret = "", ""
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

// Verify asks the API for the provider's number. A provider that passes is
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
			p.ClientSecret, p.SigningSecret = "", ""
			return &VerifyResult{Message: inv.Error(), Provider: p}, nil
		}
		return nil, err
	}
	if p.PhoneNumber != check.PhoneNumber || p.AccountName != check.AccountName || p.Cloud != check.Cloud {
		// What the API says of the number now: it can be renamed there, and
		// a provider saved before Panmail could read its number has none.
		p.PhoneNumber, p.AccountName, p.Cloud = check.PhoneNumber, check.AccountName, check.Cloud
		p.UpdatedAt = u.now().UTC()
		save := *p
		save.ClientSecret, save.SigningSecret = "", "" // the stored ones stay
		if err := u.repo.UpdateProvider(ctx, &save); err != nil {
			return nil, err
		}
		u.forget(p.ID)
	}
	if p.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.markHealthy(ctx, p)
		p.Health, p.HealthSince, p.HealthNote = entities.HealthHealthy, u.now().UTC(), ""
	}
	p.ClientSecret, p.SigningSecret = "", ""
	return &VerifyResult{OK: true, Message: p.Kind.Label() + " accepted these credentials for " + check.PhoneNumber + ".", Provider: p}, nil
}

// WebhookSetup is a provider's webhook address, under a new secret.
type WebhookSetup struct {
	Provider *entities.Provider
	// URL is the callback address. For Meta and Twilio the administrator
	// pastes it into the API's console; Qontak was told it already.
	URL string
	// VerifyToken is what Meta's console asks for with the URL. Empty for
	// the others.
	VerifyToken string
	// StatusURL is where Twilio reports statuses; Panmail names it on each
	// message, so it needs no setting.
	StatusURL string
}

// ConnectWebhooks gives the provider a webhook URL under a new secret. For
// Qontak it points the organization's webhooks at it, and Qontak calls the
// URL once to check it, so the gateway must be reachable at its public URL.
// Meta and Twilio have no API for it here: the URL comes back to paste into
// their consoles, and the old URL stops working.
func (u *Providers) ConnectWebhooks(ctx context.Context, tenantID, id string) (*WebhookSetup, error) {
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
	setup := &WebhookSetup{Provider: p, URL: hook}
	now := u.now().UTC()
	switch p.Kind.Or0() {
	case entities.KindMeta:
		setup.VerifyToken = secret
	case entities.KindTwilio:
		setup.StatusURL = StatusURL(base, p.ID)
	default:
		if err := u.connectQontak(ctx, p, base, secret, hook); err != nil {
			return nil, err
		}
	}
	if err := u.repo.SetWebhook(ctx, tenantID, p.ID, HashSecret(secret), base, now); err != nil {
		return nil, err
	}
	p.WebhookSecretHash, p.WebhookBaseURL, p.WebhookConnectedAt = HashSecret(secret), base, now
	p.ClientSecret, p.SigningSecret = "", ""
	return setup, nil
}

func (u *Providers) connectQontak(ctx context.Context, p *entities.Provider, base, secret, hook string) error {
	c, err := u.gateway.Client(p)
	if err != nil {
		return err
	}
	// The hash is stored first: Qontak checks the URL while it is being set.
	// A failure below leaves the old URL in Qontak with a secret Panmail no
	// longer accepts, until the administrator connects again.
	if err := u.repo.SetWebhook(ctx, p.TenantID, p.ID, HashSecret(secret), base, time.Time{}); err != nil {
		return err
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	if _, err := c.SetMessageInteractions(cctx, qontak.MessageInteractions{
		ReceiveMessageFromAgent: true, ReceiveMessageFromCustomer: true,
		BroadcastLogStatus: true, StatusMessage: true, URL: hook,
	}); err != nil {
		return &ProviderError{Err: err}
	}
	if _, err := c.SetWABAInteractions(cctx, true, hook); err != nil {
		return &ProviderError{Err: err}
	}
	return nil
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
