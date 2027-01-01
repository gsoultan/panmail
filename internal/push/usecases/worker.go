package usecases

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/delivery"
	"github.com/gsoultan/panmail/internal/push/deadtokens"
	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/repositories"
	"github.com/gsoultan/panmail/internal/push/stats"
	"github.com/gsoultan/panmail/internal/ratelimit"
	"github.com/gsoultan/panmail/internal/responses"
)

const (
	workerInterval = 2 * time.Second
	// batchSize is how many deliveries one claim takes.
	batchSize = 200
	// concurrency is how many sends run at once. FCM is HTTP/2, so these
	// share a few connections.
	concurrency = 32
	// claimLease is how long a claim holds before another instance may take
	// the delivery over. Far longer than one send can take.
	claimLease = 2 * time.Minute
	// maxAttempts bounds the tries of one delivery.
	maxAttempts = 6

	flushEvery   = 10 * time.Second
	probeEvery   = 2 * time.Minute
	rebuildEvery = time.Hour
	pruneEvery   = time.Hour
	// providerTTL is how long a provider read is reused. An edit, or a
	// health change made by another instance, is seen within it.
	providerTTL = 30 * time.Second

	keepAccepted = 7 * 24 * time.Hour
	keepOther    = 30 * 24 * time.Hour
	keepStats    = 400 * 24 * time.Hour
)

// retrySchedule is the wait before each retry. Retry-After from FCM wins
// when it is longer.
var retrySchedule = [...]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 2 * time.Hour}

func retryDelay(attempts int, retryAfter time.Duration) time.Duration {
	i := min(max(attempts-1, 0), len(retrySchedule)-1)
	return max(retrySchedule[i], retryAfter)
}

type cachedProvider struct {
	p  *entities.Provider
	at time.Time
}

// Worker sends queued deliveries. One runs per instance; several instances
// share the queue through claims.
type Worker struct {
	repo     repositories.Repository
	sender   Sender
	events   *events
	dead     *deadtokens.Filter
	counters *stats.Counters
	limiter  *ratelimit.Limiter
	now      func() time.Time
	trigger  chan struct{}
	// leaseEvery is how often a running batch's claim is renewed; zero is
	// claimLease/3. Tests shorten it.
	leaseEvery time.Duration
	// parallel is how many sends run at once; concurrency outside tests.
	parallel int

	rebuildSoon atomic.Bool

	mu        sync.Mutex
	providers map[string]cachedProvider
	down      map[string]bool
	errs      map[string][]time.Time

	// Only the loop goroutine touches these.
	lastFlush, lastProbe, lastRebuild, lastPrune time.Time

	// responses keeps what the provider answers; nil keeps nothing.
	responses responses.Saver
}

// SetResponses gives the worker where to keep what the provider answers.
func (w *Worker) SetResponses(s responses.Saver) { w.responses = s }

// NewWorker builds the worker. notifier and subscribed may be nil, which
// raises no webhooks.
func NewWorker(repo repositories.Repository, sender Sender, notifier Notifier, subscribed SubscribedFunc) *Worker {
	return &Worker{
		repo:      repo,
		sender:    sender,
		events:    newEvents(notifier, subscribed, time.Now),
		dead:      deadtokens.New(0),
		counters:  stats.New(),
		limiter:   ratelimit.New(),
		now:       time.Now,
		trigger:   make(chan struct{}, 1),
		parallel:  concurrency,
		providers: map[string]cachedProvider{},
		down:      map[string]bool{},
		errs:      map[string][]time.Time{},
	}
}

// Trigger wakes the worker without waiting for the next tick.
func (w *Worker) Trigger() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

// Counters is the in-memory tally the report adds to what is flushed.
func (w *Worker) Counters() *stats.Counters { return w.counters }

// KnownInvalid reports whether a token is a recorded dead token. The filter
// answers no for almost every live token without touching the database.
func (w *Worker) KnownInvalid(ctx context.Context, tenantID string, hash [16]byte) bool {
	if !w.dead.MayContain(hash) {
		return false
	}
	yes, err := w.repo.IsInvalidToken(ctx, tenantID, hash, w.now())
	if err != nil {
		// Unsure: send. One wasted call is better than a dropped push.
		return false
	}
	return yes
}

// RecordInvalid stores a dead token and adds it to the filter.
func (w *Worker) RecordInvalid(ctx context.Context, tenantID, providerID string, hash [16]byte, reason entities.ErrorCode) {
	now := w.now()
	if err := w.repo.AddInvalidToken(ctx, &entities.InvalidToken{
		TenantID: tenantID, TokenHash: hash, ProviderID: providerID, Reason: reason,
		FirstSeen: now, ExpiresAt: now.Add(entities.InvalidTokenTTL),
	}); err != nil {
		slog.Error("push: failed to record an invalid token", "tenant_id", tenantID, "error", err)
		return
	}
	if w.dead.Add(hash) {
		w.rebuildSoon.Store(true)
	}
}

// ForgetProvider drops what the worker holds for a provider.
func (w *Worker) ForgetProvider(id string) {
	w.mu.Lock()
	delete(w.providers, id)
	delete(w.down, id)
	delete(w.errs, id)
	w.mu.Unlock()
	w.limiter.Forget(id)
	w.sender.Forget(id)
}

// Start runs until ctx is done, then flushes the counts it holds.
func (w *Worker) Start(ctx context.Context) {
	w.rebuildFilter(ctx)
	ticker := time.NewTicker(workerInterval)
	defer ticker.Stop()
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		w.flush(flushCtx)
	}()
	for {
		for ctx.Err() == nil && w.RunOnce(ctx) >= batchSize {
		}
		if ctx.Err() != nil {
			return
		}
		w.housekeep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.trigger:
		}
	}
}

func (w *Worker) housekeep(ctx context.Context) {
	now := w.now()
	if now.Sub(w.lastFlush) >= flushEvery {
		w.lastFlush = now
		w.flush(ctx)
		w.sweepCaches(now)
	}
	if now.Sub(w.lastProbe) >= probeEvery {
		w.lastProbe = now
		w.probeUnhealthy(ctx)
	}
	if w.rebuildSoon.Load() || now.Sub(w.lastRebuild) >= rebuildEvery {
		w.rebuildFilter(ctx)
	}
	if now.Sub(w.lastPrune) >= pruneEvery {
		w.lastPrune = now
		n, err := w.repo.Prune(ctx, now.Add(-keepAccepted), now.Add(-keepOther), now, stats.Day(now.Add(-keepStats)))
		if err != nil {
			slog.Error("push: failed to prune history", "error", err)
		} else if n > 0 {
			slog.Info("push: pruned history", "rows", n)
		}
	}
}

func (w *Worker) flush(ctx context.Context) {
	rows := w.counters.Drain(stats.Day(w.now()))
	if len(rows) == 0 {
		return
	}
	if err := w.repo.AddDailyStats(ctx, rows); err != nil {
		slog.Error("push: failed to save counts, keeping them for the next flush", "error", err)
		w.counters.Restore(rows)
	}
}

func (w *Worker) rebuildFilter(ctx context.Context) {
	w.lastRebuild = w.now()
	w.rebuildSoon.Store(false)
	hashes, err := w.repo.InvalidTokenHashes(ctx, w.now())
	if err != nil {
		slog.Error("push: failed to load invalid tokens", "error", err)
		return
	}
	w.dead.Rebuild(hashes)
}

// sweepCaches drops providers not used for a while, so the maps hold only
// providers that send.
func (w *Worker) sweepCaches(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, c := range w.providers {
		if now.Sub(c.at) > 10*providerTTL {
			delete(w.providers, id)
			delete(w.errs, id)
			if !w.down[id] {
				delete(w.down, id)
			}
		}
	}
}

// provider returns a provider, read at most once per providerTTL. Nil when
// it is gone.
func (w *Worker) provider(ctx context.Context, id string) (*entities.Provider, error) {
	now := w.now()
	w.mu.Lock()
	c, ok := w.providers[id]
	w.mu.Unlock()
	if ok && now.Sub(c.at) < providerTTL {
		return c.p, nil
	}
	p, err := w.repo.ProviderByID(ctx, id)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.providers[id] = cachedProvider{p: p, at: now}
	if p != nil {
		w.down[id] = p.Health == entities.HealthUnhealthy
	}
	w.mu.Unlock()
	return p, nil
}

func (w *Worker) isDown(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.down[id]
}

// RunOnce sends one batch of due deliveries and reports how many it claimed.
func (w *Worker) RunOnce(ctx context.Context) int {
	ds, err := w.repo.ClaimDue(ctx, w.now(), claimLease, batchSize)
	if err != nil {
		slog.Error("push: failed to claim deliveries", "error", err)
		return 0
	}
	if len(ds) == 0 {
		return 0
	}

	msgIDs := make([]string, 0, len(ds))
	seen := make(map[string]struct{}, len(ds))
	for _, d := range ds {
		if _, ok := seen[d.MessageID]; !ok {
			seen[d.MessageID] = struct{}{}
			msgIDs = append(msgIDs, d.MessageID)
		}
	}
	msgs, err := w.repo.MessagesByID(ctx, msgIDs)
	if err != nil {
		// The claims lapse and another pass picks them up.
		slog.Error("push: failed to read messages", "error", err)
		return len(ds)
	}
	templates := make(map[string]fcm.Template, len(msgs))
	for id, m := range msgs {
		templates[id] = fcm.NewTemplate(m.TargetKind, m.Payload)
	}
	providers := map[string]*entities.Provider{}
	for _, d := range ds {
		if _, ok := providers[d.ProviderID]; ok {
			continue
		}
		p, err := w.provider(ctx, d.ProviderID)
		if err != nil {
			slog.Error("push: failed to read a provider", "provider_id", d.ProviderID, "error", err)
			return len(ds)
		}
		providers[d.ProviderID] = p
	}

	// The claim is kept alive while the batch runs: at a low provider rate
	// a batch can outlast claimLease, and a lapsed claim is another
	// instance's to send again.
	claimedAt := w.now()
	lease := delivery.HoldLease(ctx, claimedAt, delivery.LeaseConfig{
		Lease: claimLease, Every: w.leaseEvery, Now: w.now, Name: "push",
		Renew: func(ctx context.Context, now time.Time) (bool, error) {
			n, err := w.repo.RenewClaim(ctx, ds[0].ClaimToken, now)
			// No row moved: every delivery is finished, or another
			// instance took the batch over. Either way, send no more.
			return n > 0, err
		},
	})
	defer lease.Stop()

	// A fixed set of goroutines takes deliveries in turn; all are done
	// before RunOnce returns, so none outlives the batch.
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(w.parallel, len(ds)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(ds) || ctx.Err() != nil || !lease.Valid() {
					return
				}
				d := ds[i]
				tmpl, hasMsg := templates[d.MessageID]
				w.deliverSafely(ctx, lease, d, msgs[d.MessageID], tmpl, hasMsg, providers[d.ProviderID])
			}
		})
	}
	wg.Wait()
	return len(ds)
}

// deliverSafely is deliver with a panic contained to its delivery: the
// delivery fails on its own, rather than the process exiting and, once its
// claim lapses, exiting again on the same poisoned delivery.
func (w *Worker) deliverSafely(ctx context.Context, lease *delivery.Lease, d *entities.Delivery, m *entities.Message, tmpl fcm.Template, hasMsg bool, p *entities.Provider) {
	err := delivery.Guard(func() { w.deliver(ctx, lease, d, m, tmpl, hasMsg, p) })
	var pe *delivery.PanicError
	if !errors.As(err, &pe) {
		return
	}
	slog.Error("push: a delivery panicked; failing it", "id", d.ID, "panic", pe.Value, "stack", string(pe.Stack))
	_ = delivery.Guard(func() {
		w.settle(ctx, d, m, d.Target, entities.OutcomeFailed, entities.CodeOther, clip(fmt.Sprintf("internal error: %v", pe.Value)))
	})
}

func (w *Worker) deliver(ctx context.Context, lease *delivery.Lease, d *entities.Delivery, m *entities.Message, tmpl fcm.Template, hasMsg bool, p *entities.Provider) {
	now := w.now()
	target := d.Target

	switch {
	case p == nil:
		w.settle(ctx, d, m, target, entities.OutcomeRejected, entities.CodeOther, "the push provider was deleted")
		return
	case !hasMsg || m == nil:
		w.settle(ctx, d, m, target, entities.OutcomeRejected, entities.CodeOther, "the message is no longer stored")
		return
	case target == "":
		w.settle(ctx, d, m, target, entities.OutcomeRejected, entities.CodeOther, "the target is no longer stored")
		return
	case w.isDown(p.ID):
		// Paused, not failed: the delivery waits for the provider to
		// recover, and does not spend an attempt doing so.
		d.NextAttemptAt = now.Add(probeEvery)
		d.UpdatedAt = now
		if _, err := delivery.Persist(ctx, func(ctx context.Context) (bool, error) { return w.repo.Finish(ctx, d) }); err != nil {
			slog.Error("push: failed to postpone a delivery", "id", d.ID, "error", err)
		}
		return
	case d.TargetKind == entities.TargetToken && w.KnownInvalid(ctx, d.TenantID, d.TargetHash):
		d.SkippedKnownInvalid = true
		w.settle(ctx, d, m, target, entities.OutcomeInvalidToken, entities.CodeKnownInvalid, "")
		return
	}

	if !w.wait(ctx, p) || !lease.Valid() {
		// Shutting down, or the claim can no longer be relied on: leave
		// the delivery to whoever holds it next.
		return
	}
	buf := fcm.GetBuffer()
	body := tmpl.Append((*buf)[:0], target, false)
	r := w.sender.Send(ctx, p, body)
	*buf = body[:0]
	fcm.PutBuffer(buf)
	if ctx.Err() != nil && r.HTTPStatus == 0 {
		// Shutting down cut the call off before FCM answered: leave the
		// claim to lapse rather than charge an attempt to it.
		return
	}
	// FCM answered. From here on the answer is written even if shutdown
	// has begun: dropping it would let the claim lapse and the push go out
	// a second time.
	ctx = context.WithoutCancel(ctx)

	now = w.now()
	if w.responses != nil && r.HTTPStatus != 0 {
		w.responses.Save(ctx, responses.Response{
			TenantID: d.TenantID, MessageID: d.MessageID, Subject: d.ID,
			Kind: responses.KindSend, Channel: responses.ChannelPush, Source: "FCM",
			HTTPStatus: r.HTTPStatus, Body: r.Body, At: now.UTC(),
		})
	}
	d.Attempts++
	d.HTTPStatus = r.HTTPStatus
	d.ErrorCode = r.Verdict.Code
	d.ErrorText = r.ErrorText
	d.FCMMessageID = r.FCMMessageID
	o := r.Verdict.Outcome
	if o == entities.OutcomeRetrying {
		if d.Attempts >= maxAttempts {
			o = entities.OutcomeFailed
		} else {
			d.NextAttemptAt = now.Add(retryDelay(d.Attempts, r.Verdict.RetryAfter))
		}
	}
	if r.Verdict.CredentialError || o == entities.OutcomeProviderError {
		w.credentialError(ctx, p, now, r)
	} else if o == entities.OutcomeAccepted {
		w.credentialOK(p.ID)
	}
	if !w.commit(ctx, d, o, now) {
		return
	}
	if o == entities.OutcomeInvalidToken {
		w.RecordInvalid(ctx, d.TenantID, d.ProviderID, d.TargetHash, d.ErrorCode)
	}
	w.counters.Add(d.TenantID, d.ProviderID, o, d.ErrorCode, d.Platform)
	w.events.emit(ctx, d.TenantID, eventFor(o), newPushEvent(d, target, m.Metadata))
}

// settle ends a delivery without calling FCM.
func (w *Worker) settle(ctx context.Context, d *entities.Delivery, m *entities.Message, target string, o entities.Outcome, code entities.ErrorCode, text string) {
	d.ErrorCode = code
	d.ErrorText = text
	if !w.commit(ctx, d, o, w.now()) {
		return
	}
	w.counters.Add(d.TenantID, d.ProviderID, o, code, d.Platform)
	var meta map[string]string
	if m != nil {
		meta = m.Metadata
	}
	w.events.emit(ctx, d.TenantID, eventFor(o), newPushEvent(d, target, meta))
}

// commit writes the outcome, and reports whether the claim still held.
func (w *Worker) commit(ctx context.Context, d *entities.Delivery, o entities.Outcome, now time.Time) bool {
	d.Outcome = o
	d.UpdatedAt = now
	ok, err := delivery.Persist(ctx, func(ctx context.Context) (bool, error) { return w.repo.Finish(ctx, d) })
	if err != nil {
		slog.Error("push: failed to record an attempt", "id", d.ID, "error", err)
		return false
	}
	if !ok {
		slog.Warn("push: a delivery's claim lapsed before its result was written", "id", d.ID)
	}
	return ok
}

// wait holds a send until the provider's rate allows it. False when ctx
// ended first.
func (w *Worker) wait(ctx context.Context, p *entities.Provider) bool {
	rps := p.RateLimit()
	limit := ratelimit.Limit{PerMinute: rps * 60, Burst: rps}
	for {
		ok, after := w.limiter.Allow(p.ID, limit, 1)
		if ok {
			return true
		}
		t := time.NewTimer(max(after, time.Millisecond))
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

func (w *Worker) credentialOK(id string) {
	w.mu.Lock()
	if e := w.errs[id]; len(e) > 0 {
		w.errs[id] = e[:0]
	}
	w.mu.Unlock()
}

// credentialError counts an error that blames the provider, and marks it
// unhealthy when enough land within its window.
func (w *Worker) credentialError(ctx context.Context, p *entities.Provider, now time.Time, r Result) {
	n, window := p.UnhealthyThreshold()
	w.mu.Lock()
	e := w.errs[p.ID]
	keep := e[:0]
	for _, t := range e {
		if now.Sub(t) < window {
			keep = append(keep, t)
		}
	}
	if len(keep) >= n {
		keep = keep[len(keep)-n+1:]
	}
	keep = append(keep, now)
	trip := len(keep) >= n && !w.down[p.ID]
	if trip {
		w.down[p.ID] = true
		keep = keep[:0]
	}
	w.errs[p.ID] = keep
	w.mu.Unlock()
	if !trip {
		return
	}

	reason := r.Verdict.Code.Name()
	if r.ErrorText != "" {
		reason += ": " + r.ErrorText
	}
	slog.Warn("push: provider marked unhealthy, its deliveries are paused", "provider_id", p.ID, "reason", reason)
	if err := w.repo.SetProviderHealth(ctx, p.ID, entities.HealthUnhealthy, now, reason); err != nil {
		slog.Error("push: failed to record provider health", "provider_id", p.ID, "error", err)
	}
	w.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY, ProviderHealthEvent{
		ProviderID: p.ID, ProviderName: p.Name, Channel: "PUSH", Health: "UNHEALTHY", Since: now.Unix(), Reason: reason,
	})
}

// probeUnhealthy checks every unhealthy provider with a validate_only call,
// and resumes the ones that pass.
func (w *Worker) probeUnhealthy(ctx context.Context) {
	ps, err := w.repo.UnhealthyProviders(ctx)
	if err != nil {
		slog.Error("push: failed to list unhealthy providers", "error", err)
		return
	}
	for _, p := range ps {
		if ctx.Err() != nil {
			return
		}
		r := Probe(ctx, w.sender, p)
		if r.Verdict.Outcome != entities.OutcomeAccepted {
			w.mu.Lock()
			w.down[p.ID] = true
			w.mu.Unlock()
			continue
		}
		w.markHealthy(ctx, p)
	}
}

func (w *Worker) markHealthy(ctx context.Context, p *entities.Provider) {
	now := w.now()
	if err := w.repo.SetProviderHealth(ctx, p.ID, entities.HealthHealthy, now, ""); err != nil {
		slog.Error("push: failed to record provider health", "provider_id", p.ID, "error", err)
		return
	}
	w.mu.Lock()
	w.down[p.ID] = false
	delete(w.errs, p.ID)
	delete(w.providers, p.ID)
	w.mu.Unlock()
	slog.Info("push: provider recovered, its deliveries resume", "provider_id", p.ID)
	w.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED, ProviderHealthEvent{
		ProviderID: p.ID, ProviderName: p.Name, Channel: "PUSH", Health: "HEALTHY", Since: now.Unix(),
	})
	w.Trigger()
}

// ProviderChanged is called after a provider is edited or verified: its
// cached copy is dropped, and a provider that now passes is resumed.
func (w *Worker) ProviderChanged(ctx context.Context, p *entities.Provider, verified bool) {
	w.mu.Lock()
	delete(w.providers, p.ID)
	wasDown := w.down[p.ID]
	w.mu.Unlock()
	if verified && (wasDown || p.Health == entities.HealthUnhealthy) {
		w.markHealthy(ctx, p)
	}
}
