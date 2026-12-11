package usecases

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/webhook/egress"
	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
	"github.com/gsoultan/panmail/internal/webhook/repositories/stores"
	"github.com/gsoultan/panmail/pkg/cache"
	"github.com/gsoultan/panmail/pkg/secrets"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type WebhookUsecase interface {
	Create(ctx context.Context, tenantID string, req *panmailv1.CreateWebhookRequest) (*panmailv1.Webhook, error)
	List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*panmailv1.Webhook, string, error)
	Delete(ctx context.Context, tenantID, id string) error
	Update(ctx context.Context, tenantID string, req *panmailv1.UpdateWebhookRequest) (*panmailv1.Webhook, error)
	// ListActiveByEvent is cached briefly (see webhookUsecase.active). The
	// slice and the subscriptions in it are shared between callers: read
	// them, never modify them.
	ListActiveByEvent(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) ([]*entities.Webhook, error)

	// GetSubscription returns the raw subscription, secret included, for the
	// delivery worker. Distinct from the API-facing reads, which must not hand
	// the signing secret back out.
	GetSubscription(ctx context.Context, tenantID, id string) (*entities.Webhook, error)
}

type webhookUsecase struct {
	repo stores.WebhookRepository

	// Set when the operator has restricted webhooks to public addresses; nil
	// leaves every URL acceptable. See RestrictTargets.
	restrict bool
	resolver egress.Resolver

	// active caches ListActiveByEvent per tenant and event.
	//
	// It runs for every recorded event, which is twice per delivered
	// recipient (SENT and DELIVERED), and almost always finds nothing: profiled
	// end to end it was 2 of the 7 statements every send cost, with no webhook
	// configured anywhere. Subscriptions change a few times a month.
	//
	// Writes through this instance clear the tenant at once. Another
	// instance's write is seen within activeTTL: a subscription created there
	// starts receiving events up to that long later, and one disabled there is
	// still enqueued for that long -- the delivery worker re-reads it before
	// sending and finishes it as disabled, so nothing reaches the endpoint.
	active *cache.TTLCache[[]*entities.Webhook]

	// generation is bumped by every write, under mu, so a read that started
	// before a write cannot cache what it read after the write cleared it.
	mu         sync.Mutex
	generation uint64
}

const (
	// activeTTL bounds how stale another instance's subscription change can
	// be here. The same as the filter rules' cache, for the same reason.
	activeTTL = 10 * time.Second

	// activeMaxEntries bounds the cache: one entry per tenant and event that
	// fired within the TTL.
	activeMaxEntries = 8192
)

func activeKey(tenantID string, event panmailv1.WebhookTriggerEvent) string {
	return tenantID + "|" + strconv.Itoa(int(event))
}

// invalidate drops every cached event list of a tenant after a write. Every
// event, because an update can add or remove any of them.
func (u *webhookUsecase) invalidate(tenantID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.generation++
	for value := range panmailv1.WebhookTriggerEvent_name {
		u.active.Delete(activeKey(tenantID, panmailv1.WebhookTriggerEvent(value)))
	}
}

// Option configures a WebhookUsecase.
type Option func(*webhookUsecase)

// RestrictTargets refuses to save a subscription whose URL is, or resolves
// to, a private or reserved address (see egress.Disallowed). A nil resolver
// uses the system's. The refusal wraps egress.ErrDisallowed.
//
// A courtesy, not the control: the delivery worker checks the address it
// actually connects to, which is what stops a name that resolves elsewhere
// later. This is what lets the tenant see why at the moment they save it.
func RestrictTargets(resolver egress.Resolver) Option {
	return func(u *webhookUsecase) {
		u.restrict = true
		u.resolver = resolver
	}
}

func NewWebhookUsecase(repo stores.WebhookRepository, opts ...Option) WebhookUsecase {
	u := &webhookUsecase{
		repo:   repo,
		active: cache.NewWithLimit[[]*entities.Webhook](activeTTL, activeMaxEntries),
	}
	for _, opt := range opts {
		opt(u)
	}
	return u
}

func (u *webhookUsecase) checkTarget(ctx context.Context, raw string) error {
	if !u.restrict {
		return nil
	}
	return egress.CheckURL(ctx, u.resolver, raw)
}

func (u *webhookUsecase) Create(ctx context.Context, tenantID string, req *panmailv1.CreateWebhookRequest) (*panmailv1.Webhook, error) {
	if err := u.checkTarget(ctx, req.Url); err != nil {
		return nil, err
	}
	events := make([]int32, len(req.Events))
	for i, e := range req.Events {
		events[i] = int32(e)
	}

	// Generated here rather than accepted from the caller: a secret chosen by
	// whoever is configuring the webhook is a secret someone reused.
	secret, err := secrets.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("failed to generate a webhook signing secret: %w", err)
	}

	w := &entities.Webhook{
		ID:        uuid.New().String(),
		TenantID:  tenantID,
		Name:      req.Name,
		URL:       req.Url,
		Events:    events,
		Active:    true,
		Secret:    secret,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	err = u.repo.Create(ctx, w)
	u.invalidate(tenantID)
	if err != nil {
		return nil, err
	}

	// Returned once, on creation only. Handing it back on every read would
	// make each list response a way to obtain it.
	created := u.toProto(w)
	created.Secret = secret
	return created, nil
}

func (u *webhookUsecase) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*panmailv1.Webhook, string, error) {
	webhooks, nextPageToken, err := u.repo.List(ctx, tenantID, pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}

	res := make([]*panmailv1.Webhook, len(webhooks))
	for i, w := range webhooks {
		res[i] = u.toProto(w)
	}
	return res, nextPageToken, nil
}

func (u *webhookUsecase) Delete(ctx context.Context, tenantID, id string) error {
	err := u.repo.Delete(ctx, tenantID, id)
	u.invalidate(tenantID)
	return err
}

func (u *webhookUsecase) Update(ctx context.Context, tenantID string, req *panmailv1.UpdateWebhookRequest) (*panmailv1.Webhook, error) {
	if err := u.checkTarget(ctx, req.Url); err != nil {
		return nil, err
	}
	events := make([]int32, len(req.Events))
	for i, e := range req.Events {
		events[i] = int32(e)
	}

	w := &entities.Webhook{
		ID:        req.Id,
		TenantID:  tenantID,
		Name:      req.Name,
		URL:       req.Url,
		Events:    events,
		Active:    req.Active,
		UpdatedAt: time.Now(),
	}

	err := u.repo.Update(ctx, w)
	u.invalidate(tenantID)
	if err != nil {
		return nil, err
	}

	// Fetch full object to return
	full, err := u.repo.GetByID(ctx, tenantID, req.Id)
	if err != nil {
		return nil, err
	}

	return u.toProto(full), nil
}

func (u *webhookUsecase) ListActiveByEvent(ctx context.Context, tenantID string, event panmailv1.WebhookTriggerEvent) ([]*entities.Webhook, error) {
	key := activeKey(tenantID, event)
	if subs, ok := u.active.Get(key); ok {
		return subs, nil
	}

	u.mu.Lock()
	generation := u.generation
	u.mu.Unlock()

	subs, err := u.repo.ListActiveByEvent(ctx, tenantID, int32(event))
	if err != nil {
		return nil, err
	}

	u.mu.Lock()
	if u.generation == generation {
		u.active.Put(key, subs)
	}
	u.mu.Unlock()
	return subs, nil
}

func (u *webhookUsecase) toProto(w *entities.Webhook) *panmailv1.Webhook {
	events := make([]panmailv1.WebhookTriggerEvent, len(w.Events))
	for i, e := range w.Events {
		events[i] = panmailv1.WebhookTriggerEvent(e)
	}

	return &panmailv1.Webhook{
		Id:        w.ID,
		TenantId:  w.TenantID,
		Name:      w.Name,
		Url:       w.URL,
		Events:    events,
		Active:    w.Active,
		CreatedAt: timestamppb.New(w.CreatedAt),
	}
}

func (u *webhookUsecase) GetSubscription(ctx context.Context, tenantID, id string) (*entities.Webhook, error) {
	return u.repo.GetByID(ctx, tenantID, id)
}
