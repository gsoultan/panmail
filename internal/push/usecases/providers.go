package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/repositories"
)

// Errors the API turns into a status. InvalidError carries the reason a
// request was refused.
var (
	ErrProviderNotFound      = errors.New("push: no push provider with that id")
	ErrMessageNotFound       = errors.New("push: no push message with that id")
	ErrEncryptionUnavailable = errors.New(
		"push: a service account needs a data encryption key, and this gateway has none")
	ErrIdempotencyConflict = errors.New(
		"push: this idempotency_key was already used for a different push")
)

// InvalidError is a request refused for what it asks.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

func invalid(format string, args ...any) error {
	return &InvalidError{Err: fmt.Errorf(format, args...)}
}

func invalidErr(err error) error { return &InvalidError{Err: err} }

// Bounds on provider settings.
const (
	maxProviderName     = 100
	maxTTLSeconds       = 2_419_200
	maxRatePerSecond    = 100_000
	maxUnhealthyErrors  = 1_000
	maxUnhealthyWindow  = 86_400
	verifyTimeout       = 20 * time.Second
	draftProviderPrefix = "verify-"
)

// Providers manages a tenant's push providers.
type Providers struct {
	repo                repositories.Repository
	worker              *Worker
	sender              Sender
	encryptionAvailable bool
	now                 func() time.Time
	newID               func() string
}

// NewProviders builds the usecase.
func NewProviders(repo repositories.Repository, worker *Worker, sender Sender, encryptionAvailable bool) *Providers {
	return &Providers{
		repo: repo, worker: worker, sender: sender, encryptionAvailable: encryptionAvailable,
		now: time.Now, newID: func() string { return uuid.New().String() },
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

// normalise checks and defaults the settings an administrator edits.
func normalise(p *entities.Provider) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > maxProviderName || !utf8.ValidString(p.Name) {
		return invalid("name is required and must be at most %d characters", maxProviderName)
	}
	switch p.AndroidPriority {
	case "":
		p.AndroidPriority = "high"
	case "high", "normal":
	default:
		return invalidErr(fcm.ErrBadPriority)
	}
	if p.TTLSeconds < 0 || p.TTLSeconds > maxTTLSeconds {
		return invalidErr(fcm.ErrTTLRange)
	}
	if p.RateLimitPerSecond < 0 || p.RateLimitPerSecond > maxRatePerSecond {
		return invalid("rate_limit_per_second must be between 0 (default) and %d", maxRatePerSecond)
	}
	if p.UnhealthyAfterErrors < 0 || p.UnhealthyAfterErrors > maxUnhealthyErrors {
		return invalid("unhealthy_after_errors must be between 0 (default) and %d", maxUnhealthyErrors)
	}
	if p.UnhealthyWindowSeconds < 0 || p.UnhealthyWindowSeconds > maxUnhealthyWindow {
		return invalid("unhealthy_window_seconds must be between 0 (default) and %d", maxUnhealthyWindow)
	}
	return nil
}

// applyCredentials reads a service account into p's public fields.
func applyCredentials(p *entities.Provider) error {
	creds, err := fcm.ParseCredentials(p.ServiceAccountJSON)
	if err != nil {
		return invalidErr(err)
	}
	p.ProjectID = creds.ProjectID
	p.ClientEmail = creds.ClientEmail
	p.KeyID = creds.KeyID
	return nil
}

// Create stores a provider. The service account is required.
func (u *Providers) Create(ctx context.Context, tenantID string, in *entities.Provider) (*entities.Provider, error) {
	if !u.encryptionAvailable {
		return nil, ErrEncryptionUnavailable
	}
	p := *in
	p.ID = u.newID()
	p.TenantID = tenantID
	if err := normalise(&p); err != nil {
		return nil, err
	}
	if p.ServiceAccountJSON == "" {
		return nil, invalid("service_account_json is required")
	}
	if err := applyCredentials(&p); err != nil {
		return nil, err
	}
	now := u.now().UTC()
	p.Health = entities.HealthHealthy
	p.HealthSince, p.HealthNote = now, ""
	p.CreatedAt, p.UpdatedAt = now, now
	if err := u.repo.CreateProvider(ctx, &p); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return nil, invalidErr(err)
		}
		return nil, err
	}
	p.ServiceAccountJSON = ""
	return &p, nil
}

// Update changes a provider. An empty service account keeps the stored one.
func (u *Providers) Update(ctx context.Context, tenantID string, in *entities.Provider) (*entities.Provider, error) {
	cur, err := u.repo.GetProvider(ctx, tenantID, in.ID, false)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, ErrProviderNotFound
	}
	p := *in
	p.TenantID = tenantID
	if err := normalise(&p); err != nil {
		return nil, err
	}
	if p.ServiceAccountJSON != "" {
		if !u.encryptionAvailable {
			return nil, ErrEncryptionUnavailable
		}
		if err := applyCredentials(&p); err != nil {
			return nil, err
		}
	} else {
		p.ProjectID, p.ClientEmail, p.KeyID = cur.ProjectID, cur.ClientEmail, cur.KeyID
	}
	p.Health, p.HealthSince, p.HealthNote = cur.Health, cur.HealthSince, cur.HealthNote
	p.CreatedAt = cur.CreatedAt
	p.UpdatedAt = u.now().UTC()
	if err := u.repo.UpdateProvider(ctx, &p); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return nil, invalidErr(err)
		}
		return nil, err
	}
	if u.worker != nil {
		u.worker.ProviderChanged(ctx, &p, false)
	}
	p.ServiceAccountJSON = ""
	return &p, nil
}

// Delete removes a provider. Its history stays until pruned; deliveries
// still queued for it fail when the worker reaches them.
func (u *Providers) Delete(ctx context.Context, tenantID, id string) error {
	ok, err := u.repo.DeleteProvider(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrProviderNotFound
	}
	if u.worker != nil {
		u.worker.ForgetProvider(id)
	} else {
		u.sender.Forget(id)
	}
	return nil
}

// VerifyResult is what a verification found.
type VerifyResult struct {
	OK      bool
	Message string
	Latency time.Duration
}

// Verify checks a stored provider (id) or one not saved yet (draft) by
// asking FCM to validate a message to the health topic. A stored provider
// that passes is marked healthy and its paused deliveries resume.
func (u *Providers) Verify(ctx context.Context, tenantID, id string, draft *entities.Provider) (*VerifyResult, error) {
	var p *entities.Provider
	switch {
	case id != "":
		var err error
		if p, err = u.repo.GetProvider(ctx, tenantID, id, true); err != nil {
			return nil, err
		}
		if p == nil {
			return nil, ErrProviderNotFound
		}
	case draft != nil && draft.ServiceAccountJSON != "":
		d := *draft
		if err := applyCredentials(&d); err != nil {
			return &VerifyResult{OK: false, Message: err.Error()}, nil
		}
		d.ID = draftProviderPrefix + u.newID()
		d.TenantID = tenantID
		p = &d
		defer u.sender.Forget(d.ID)
	default:
		return nil, invalid("give the id of a stored provider, or a provider with service_account_json")
	}

	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	start := u.now()
	r := Probe(ctx, u.sender, p)
	out := &VerifyResult{Latency: u.now().Sub(start)}
	if r.Verdict.Outcome == entities.OutcomeAccepted {
		out.OK = true
		out.Message = fmt.Sprintf("FCM accepted these credentials for project %s.", p.ProjectID)
		if id != "" && u.worker != nil {
			u.worker.ProviderChanged(ctx, p, true)
		}
		return out, nil
	}
	out.Message = r.Verdict.Code.Name() + ": " + r.Verdict.Code.Text()
	if r.ErrorText != "" {
		out.Message += " FCM said: " + r.ErrorText
	}
	return out, nil
}
