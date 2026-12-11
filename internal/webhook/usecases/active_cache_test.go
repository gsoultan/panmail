package usecases

import (
	"context"
	"slices"
	"sync"
	"testing"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
)

// memRepo is a WebhookRepository that counts the lookups the send path makes.
type memRepo struct {
	mu      sync.Mutex
	hooks   map[string]*entities.Webhook
	lookups int

	// during, when set, runs inside ListActiveByEvent after the rows are read,
	// to put a write between a read and the caching of what it read.
	during func()
}

func newMemRepo() *memRepo { return &memRepo{hooks: map[string]*entities.Webhook{}} }

func (r *memRepo) Create(_ context.Context, w *entities.Webhook) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks[w.ID] = w
	return nil
}

func (r *memRepo) List(context.Context, string, int, string) ([]*entities.Webhook, string, error) {
	return nil, "", nil
}

func (r *memRepo) GetByID(_ context.Context, _, id string) (*entities.Webhook, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hooks[id], nil
}

func (r *memRepo) Update(_ context.Context, w *entities.Webhook) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks[w.ID] = w
	return nil
}

func (r *memRepo) Delete(_ context.Context, _, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hooks, id)
	return nil
}

func (r *memRepo) ListActiveByEvent(_ context.Context, tenantID string, event int32) ([]*entities.Webhook, error) {
	r.mu.Lock()
	r.lookups++
	var out []*entities.Webhook
	for _, w := range r.hooks {
		if w.TenantID == tenantID && w.Active && slices.Contains(w.Events, event) {
			out = append(out, w)
		}
	}
	during := r.during
	r.during = nil
	r.mu.Unlock()
	if during != nil {
		during()
	}
	return out, nil
}

func (r *memRepo) lookupCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lookups
}

const delivered = panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED

// Every recorded event asks for the tenant's subscriptions, twice per
// delivered recipient, and the answer is nearly always the same -- usually
// none. Profiled end to end, those lookups were 2 of the 7 statements a send
// cost. Repeats within the TTL are answered from memory.
func TestSubscriptionLookupsAreServedFromMemory(t *testing.T) {
	repo := newMemRepo()
	u := NewWebhookUsecase(repo)
	ctx := context.Background()

	for range 100 {
		subs, err := u.ListActiveByEvent(ctx, "t1", delivered)
		if err != nil {
			t.Fatal(err)
		}
		if len(subs) != 0 {
			t.Fatalf("got %d subscriptions, want none", len(subs))
		}
	}
	if got := repo.lookupCount(); got != 1 {
		t.Fatalf("100 lookups reached the database %d times, want 1", got)
	}
}

// A subscription created, changed or deleted through this instance takes
// effect on the very next event, not after the TTL.
func TestASubscriptionWriteTakesEffectImmediately(t *testing.T) {
	repo := newMemRepo()
	u := NewWebhookUsecase(repo)
	ctx := context.Background()

	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 0 {
		t.Fatalf("got %d subscriptions before any were created", len(subs))
	}

	created, err := u.Create(ctx, "t1", &panmailv1.CreateWebhookRequest{
		Name: "hook", Url: "https://example.com/hook",
		Events: []panmailv1.WebhookTriggerEvent{delivered},
	})
	if err != nil {
		t.Fatal(err)
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 1 {
		t.Fatalf("after Create: got %d subscriptions, want 1", len(subs))
	}

	if _, err := u.Update(ctx, "t1", &panmailv1.UpdateWebhookRequest{
		Id: created.Id, Name: "hook", Url: "https://example.com/hook",
		Events: []panmailv1.WebhookTriggerEvent{delivered}, Active: false,
	}); err != nil {
		t.Fatal(err)
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 0 {
		t.Fatalf("after disabling: got %d subscriptions, want none", len(subs))
	}

	if _, err := u.Update(ctx, "t1", &panmailv1.UpdateWebhookRequest{
		Id: created.Id, Name: "hook", Url: "https://example.com/hook",
		Events: []panmailv1.WebhookTriggerEvent{delivered}, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 1 {
		t.Fatalf("after enabling: got %d subscriptions, want 1", len(subs))
	}

	if err := u.Delete(ctx, "t1", created.Id); err != nil {
		t.Fatal(err)
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 0 {
		t.Fatalf("after Delete: got %d subscriptions, want none", len(subs))
	}
}

// A lookup that read the table before a write, and finishes after it, must not
// cache what it read: that would undo the write for a whole TTL.
func TestALookupRacingAWriteDoesNotCacheTheOldAnswer(t *testing.T) {
	repo := newMemRepo()
	u := NewWebhookUsecase(repo)
	ctx := context.Background()

	repo.during = func() {
		if _, err := u.Create(ctx, "t1", &panmailv1.CreateWebhookRequest{
			Name: "hook", Url: "https://example.com/hook",
			Events: []panmailv1.WebhookTriggerEvent{delivered},
		}); err != nil {
			t.Error(err)
		}
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 0 {
		t.Fatalf("the racing read saw %d subscriptions, want the none it read", len(subs))
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 1 {
		t.Fatalf("after the racing write: got %d subscriptions, want 1", len(subs))
	}
}

// Tenants do not share entries.
func TestSubscriptionLookupsAreKeptPerTenant(t *testing.T) {
	repo := newMemRepo()
	u := NewWebhookUsecase(repo)
	ctx := context.Background()

	if _, err := u.Create(ctx, "t1", &panmailv1.CreateWebhookRequest{
		Name: "hook", Url: "https://example.com/hook",
		Events: []panmailv1.WebhookTriggerEvent{delivered},
	}); err != nil {
		t.Fatal(err)
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t1", delivered); len(subs) != 1 {
		t.Fatalf("t1: got %d, want 1", len(subs))
	}
	if subs, _ := u.ListActiveByEvent(ctx, "t2", delivered); len(subs) != 0 {
		t.Fatalf("t2: got %d, want 0", len(subs))
	}
}
