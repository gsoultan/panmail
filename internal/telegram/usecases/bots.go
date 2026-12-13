package usecases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"mime"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
)

// WebhookPath is where the bots' webhooks arrive: WebhookPath + "<bot id>".
// Telegram names the secret in a header, so it is not in the URL.
const WebhookPath = "/hooks/telegram/"

// SecretHeader carries the webhook's secret on every call Telegram makes.
const SecretHeader = "X-Telegram-Bot-Api-Secret-Token"

// Bounds on an upload. The Bot API takes files up to 50 MB, but the RPC
// carrying one is bounded at 48 MiB, and JSON spells bytes in base64, a
// third longer.
const (
	MaxUpload = 35 << 20
	maxPhoto  = 10 << 20
	// mediaKeep is how long an uploaded file is kept for sends to use.
	mediaKeep  = 7 * 24 * time.Hour
	maxBotName = 100
	maxRate    = 1000
)

// Bots connects Telegram bots and their webhooks.
type Bots struct {
	repo                repositories.Repository
	gateway             *Gateway
	worker              *Worker
	encryptionAvailable bool
	publicURL           func() string
	now                 func() time.Time
	newID               func() string
}

// NewBots builds the usecase. publicURL is the gateway's public base URL,
// read when a webhook is connected.
func NewBots(repo repositories.Repository, gateway *Gateway, worker *Worker, encryptionAvailable bool, publicURL func() string) *Bots {
	if publicURL == nil {
		publicURL = func() string { return "" }
	}
	return &Bots{
		repo: repo, gateway: gateway, worker: worker, encryptionAvailable: encryptionAvailable,
		publicURL: publicURL, now: time.Now, newID: func() string { return uuid.New().String() },
	}
}

// List returns the tenant's bots, without tokens.
func (u *Bots) List(ctx context.Context, tenantID string) ([]*entities.Bot, error) {
	return u.repo.ListBots(ctx, tenantID)
}

// Get returns a bot without its token.
func (u *Bots) Get(ctx context.Context, tenantID, id string) (*entities.Bot, error) {
	b, err := u.repo.GetBot(ctx, tenantID, id, false)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrBotNotFound
	}
	return b, nil
}

func (u *Bots) withToken(ctx context.Context, tenantID, id string) (*entities.Bot, error) {
	b, err := u.repo.GetBot(ctx, tenantID, id, true)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrBotNotFound
	}
	return b, nil
}

func (u *Bots) normalise(b *entities.Bot) error {
	b.Name = strings.TrimSpace(b.Name)
	b.Token = strings.TrimSpace(b.Token)
	switch {
	case b.Name == "" || utf8.RuneCountInString(b.Name) > maxBotName || strings.ContainsAny(b.Name, "\n\r"):
		return invalid("name must be one line of 1 to %d characters", maxBotName)
	case b.Token != "" && !botapi.ValidToken(b.Token):
		return invalid("token must be the bot token @BotFather gave, such as 123456789:AAE...")
	case b.RateLimitPerSecond < 0 || b.RateLimitPerSecond > maxRate:
		return invalid("rate_limit_per_second must be between 0 (Telegram's default of %d) and %d",
			entities.DefaultRatePerSecond, maxRate)
	}
	return nil
}

// lookUp asks Telegram who the token belongs to and copies it onto b.
func (u *Bots) lookUp(ctx context.Context, b *entities.Bot) error {
	c, err := u.gateway.Draft(b.Token)
	if err != nil {
		return invalid("%s", strings.TrimPrefix(err.Error(), "telegram: "))
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	me, err := c.GetMe(ctx)
	if err != nil {
		var api *botapi.APIError
		if errors.As(err, &api) && api.Unauthorized() {
			return invalid("Telegram refused this token; copy it again from @BotFather, or use /revoke there for a new one")
		}
		return &TelegramError{Err: err}
	}
	if !me.IsBot {
		return invalid("this token does not belong to a bot")
	}
	b.TelegramID, b.Username, b.FirstName = me.ID, me.Username, me.FirstName
	b.CanJoinGroups, b.CanReadAllGroupMessages = me.CanJoinGroups, me.CanReadAllGroupMessages
	return nil
}

// Create checks the token with Telegram and stores the bot.
func (u *Bots) Create(ctx context.Context, tenantID string, in *entities.Bot) (*entities.Bot, error) {
	if !u.encryptionAvailable {
		return nil, ErrEncryptionUnavailable
	}
	b := *in
	b.ID, b.TenantID = u.newID(), tenantID
	if err := u.normalise(&b); err != nil {
		return nil, err
	}
	if b.Token == "" {
		return nil, invalid("token is required: the bot token @BotFather gave")
	}
	if err := u.lookUp(ctx, &b); err != nil {
		return nil, err
	}
	now := u.now().UTC()
	b.Health, b.HealthSince, b.HealthNote = entities.HealthHealthy, now, ""
	b.WebhookSecretHash, b.WebhookBaseURL, b.WebhookConnectedAt = "", "", time.Time{}
	b.CreatedAt, b.UpdatedAt = now, now
	if err := u.repo.CreateBot(ctx, &b); err != nil {
		if errors.Is(err, repositories.ErrBotNameTaken) {
			return nil, &InvalidError{Err: err}
		}
		return nil, err
	}
	b.Token = ""
	return &b, nil
}

// Update changes a bot's name, rate or token. A new token is checked with
// Telegram and must belong to the same bot: another bot is a new bot. A
// change of token drops the webhook, which Telegram keeps per token only
// until the old one is revoked; connect it again.
func (u *Bots) Update(ctx context.Context, tenantID string, in *entities.Bot) (*entities.Bot, error) {
	cur, err := u.withToken(ctx, tenantID, in.ID)
	if err != nil {
		return nil, err
	}
	b := *cur
	b.Name, b.Token, b.RateLimitPerSecond = in.Name, in.Token, in.RateLimitPerSecond
	if err := u.normalise(&b); err != nil {
		return nil, err
	}
	tokenChanged := b.Token != "" && b.Token != cur.Token
	if tokenChanged {
		if !u.encryptionAvailable {
			return nil, ErrEncryptionUnavailable
		}
		if err := u.lookUp(ctx, &b); err != nil {
			return nil, err
		}
		if b.TelegramID != cur.TelegramID {
			return nil, invalid("this token belongs to @%s, not @%s; add it as a new bot", b.Username, cur.Username)
		}
		b.Health, b.HealthSince, b.HealthNote = entities.HealthHealthy, u.now().UTC(), ""
	} else {
		b.Token = ""
	}
	b.UpdatedAt = u.now().UTC()
	if err := u.repo.UpdateBot(ctx, &b); err != nil {
		if errors.Is(err, repositories.ErrBotNameTaken) {
			return nil, &InvalidError{Err: err}
		}
		return nil, err
	}
	u.forget(b.ID)
	if tokenChanged && cur.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.emitRecovered(ctx, &b)
	}
	b.Token = ""
	return &b, nil
}

func (u *Bots) forget(id string) {
	u.gateway.Forget(id)
	if u.worker != nil {
		u.worker.ForgetBot(id)
	}
}

// Delete removes a bot with its uploads and inbox, after asking Telegram to
// stop calling its webhook. Its sends stay until pruned; deliveries still
// queued for it fail when the worker reaches them.
func (u *Bots) Delete(ctx context.Context, tenantID, id string) error {
	b, err := u.withToken(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if b.WebhookSecretHash != "" {
		if c, err := u.gateway.Client(b); err == nil {
			cctx, cancel := withTimeout(ctx)
			// Best effort: a refused or revoked token has no webhook to keep.
			_ = c.DeleteWebhook(cctx, false)
			cancel()
		}
	}
	ok, err := u.repo.DeleteBot(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBotNotFound
	}
	u.forget(id)
	return nil
}

// WebhookInfo is the bot's webhook as Telegram reports it.
type WebhookInfo struct {
	URL                string
	PendingUpdateCount int
	LastErrorAt        time.Time
	LastErrorMessage   string
	// PointsHere: Telegram calls this gateway's address for the bot.
	PointsHere bool
}

// VerifyResult is what a verification found.
type VerifyResult struct {
	OK      bool
	Message string
	Bot     *entities.Bot
	Webhook *WebhookInfo
}

// Verify asks Telegram for the bot and its webhook. A bot that passes is
// marked healthy, its details refreshed and its waiting sends resumed.
func (u *Bots) Verify(ctx context.Context, tenantID, id string) (*VerifyResult, error) {
	b, err := u.withToken(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	check := *b
	if err := u.lookUp(ctx, &check); err != nil {
		var inv *InvalidError
		var tg *TelegramError
		if errors.As(err, &inv) || errors.As(err, &tg) {
			b.Token = ""
			return &VerifyResult{Message: err.Error(), Bot: b}, nil
		}
		return nil, err
	}
	changed := check.Username != b.Username || check.FirstName != b.FirstName ||
		check.CanJoinGroups != b.CanJoinGroups || check.CanReadAllGroupMessages != b.CanReadAllGroupMessages
	if changed {
		check.Token = ""
		check.UpdatedAt = u.now().UTC()
		if err := u.repo.UpdateBot(ctx, &check); err != nil {
			return nil, err
		}
		u.forget(b.ID)
		b.Username, b.FirstName = check.Username, check.FirstName
		b.CanJoinGroups, b.CanReadAllGroupMessages, b.UpdatedAt = check.CanJoinGroups, check.CanReadAllGroupMessages, check.UpdatedAt
	}
	if b.Health == entities.HealthUnhealthy && u.worker != nil {
		u.worker.markHealthy(ctx, b)
		b.Health, b.HealthSince, b.HealthNote = entities.HealthHealthy, u.now().UTC(), ""
	}
	res := &VerifyResult{OK: true, Message: "Telegram accepted the token of @" + b.Username + ".", Bot: b}
	if wh, err := u.webhookInfo(ctx, b); err == nil {
		res.Webhook = wh
		switch {
		case b.WebhookSecretHash != "" && !wh.PointsHere:
			res.Message += " Its webhook no longer points at this gateway; connect it again to receive messages."
		case wh.LastErrorMessage != "" && wh.LastErrorAt.After(u.now().Add(-time.Hour)):
			res.Message += " Telegram last failed to deliver an update: " + clip(wh.LastErrorMessage)
		}
	}
	b.Token = ""
	return res, nil
}

func (u *Bots) webhookURL(b *entities.Bot, base string) string { return WebhookURL(base, b.ID) }

// WebhookURL is where Telegram calls for a bot.
func WebhookURL(base, botID string) string {
	return strings.TrimRight(base, "/") + WebhookPath + botID
}

func (u *Bots) webhookInfo(ctx context.Context, b *entities.Bot) (*WebhookInfo, error) {
	c, err := u.gateway.Client(b)
	if err != nil {
		return nil, err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	wi, err := c.GetWebhookInfo(ctx)
	if err != nil {
		return nil, err
	}
	out := &WebhookInfo{URL: wi.URL, PendingUpdateCount: wi.PendingUpdateCount, LastErrorMessage: wi.LastErrorMessage}
	if wi.LastErrorDate > 0 {
		out.LastErrorAt = time.Unix(wi.LastErrorDate, 0).UTC()
	}
	out.PointsHere = b.WebhookBaseURL != "" && wi.URL == u.webhookURL(b, b.WebhookBaseURL)
	return out, nil
}

// telegramPorts are the ports Telegram calls a webhook on.
var telegramPorts = []string{"", "443", "80", "88", "8443"}

func (u *Bots) base() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(u.publicURL()), "/")
	bu, err := url.Parse(base)
	if base == "" || err != nil || bu.Host == "" {
		return "", ErrNoPublicURL
	}
	if u.gateway.anyBaseURL {
		return base, nil
	}
	ok := false
	for _, p := range telegramPorts {
		ok = ok || bu.Port() == p
	}
	if bu.Scheme != "https" || !ok {
		return "", ErrNoPublicURL
	}
	return base, nil
}

// ConnectWebhook points the bot's updates at this gateway under a new
// secret. Telegram checks nothing at once: an unreachable address shows
// later as the webhook's last error, which Verify reports.
func (u *Bots) ConnectWebhook(ctx context.Context, tenantID, id string, dropPending bool) (*entities.Bot, error) {
	b, err := u.withToken(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	base, err := u.base()
	if err != nil {
		return nil, err
	}
	secret, err := newSecret()
	if err != nil {
		return nil, err
	}
	c, err := u.gateway.Client(b)
	if err != nil {
		return nil, err
	}
	// The hash is stored first: Telegram may call as soon as the URL is set.
	// A failure below leaves Telegram calling with the old secret, refused
	// until the administrator connects again.
	now := u.now().UTC()
	if err := u.repo.SetWebhook(ctx, tenantID, b.ID, HashSecret(secret), base, time.Time{}); err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := c.SetWebhook(cctx, botapi.WebhookParams{
		URL: u.webhookURL(b, base), SecretToken: secret, AllowedUpdates: botapi.AllowedUpdates,
		DropPendingUpdates: dropPending, MaxConnections: 40,
	}); err != nil {
		return nil, &TelegramError{Err: err}
	}
	if err := u.repo.SetWebhook(ctx, tenantID, b.ID, HashSecret(secret), base, now); err != nil {
		return nil, err
	}
	b.WebhookSecretHash, b.WebhookBaseURL, b.WebhookConnectedAt = HashSecret(secret), base, now
	b.Token = ""
	return b, nil
}

// DisconnectWebhook asks Telegram to stop calling and forgets the secret.
// Telegram keeps undelivered updates for a day, for a later connection.
func (u *Bots) DisconnectWebhook(ctx context.Context, tenantID, id string) (*entities.Bot, error) {
	b, err := u.withToken(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	c, err := u.gateway.Client(b)
	if err != nil {
		return nil, err
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := c.DeleteWebhook(cctx, false); err != nil {
		var api *botapi.APIError
		if !errors.As(err, &api) || !api.Unauthorized() {
			return nil, &TelegramError{Err: err}
		}
	}
	if err := u.repo.SetWebhook(ctx, tenantID, b.ID, "", "", time.Time{}); err != nil {
		return nil, err
	}
	b.WebhookSecretHash, b.WebhookBaseURL, b.WebhookConnectedAt = "", "", time.Time{}
	b.Token = ""
	return b, nil
}

// UploadMedia keeps a file for sends of the bot to carry, for seven days.
// Telegram gets it with the first delivery that uses it, and its id for the
// file serves the rest.
func (u *Bots) UploadMedia(ctx context.Context, tenantID, id, fileName, contentType string, content []byte) (*entities.Media, error) {
	b, err := u.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	fileName = strings.TrimSpace(fileName)
	contentType = strings.TrimSpace(contentType)
	switch {
	case len(content) == 0:
		return nil, invalid("the file is empty")
	case len(content) > MaxUpload:
		return nil, invalid("a file is at most %d MB here; give Telegram a media_url for a larger one", MaxUpload>>20)
	case fileName == "" || len(fileName) > 255 || strings.ContainsAny(fileName, "/\\\r\n\x00") || !utf8.ValidString(fileName):
		return nil, invalid("file_name must be a plain file name of at most 255 bytes")
	case len(contentType) > 255 || strings.ContainsAny(contentType, "\r\n"):
		return nil, invalid("content_type is not valid")
	}
	if contentType == "" {
		contentType = mime.TypeByExtension(path.Ext(fileName))
	}
	now := u.now().UTC()
	m := &entities.Media{
		ID: u.newID(), TenantID: tenantID, BotID: b.ID, FileName: fileName,
		ContentType: contentType, Size: int64(len(content)), Content: content, CreatedAt: now,
	}
	if err := u.repo.CreateMedia(ctx, m); err != nil {
		return nil, err
	}
	m.Content = nil
	return m, nil
}

// newSecret is a webhook secret: 32 random bytes in the characters Telegram
// allows (A-Z, a-z, 0-9, _ and -).
func newSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// HashSecret is what is stored of a webhook secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
