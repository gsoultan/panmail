package usecases

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/delivery"
	"github.com/gsoultan/panmail/internal/ratelimit"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

const (
	workerInterval = 2 * time.Second
	// batchSize is how many direct deliveries one claim takes.
	batchSize = 100
	// concurrency is how many direct sends run at once. Qontak's rate limit
	// binds long before this does.
	concurrency = 8
	// claimLease is how long a direct claim holds before another instance
	// may take the delivery over.
	claimLease = 2 * time.Minute
	// bulkLease is the same for a bulk send, whose upload can be large.
	bulkLease = 10 * time.Minute
	bulkBatch = 5
	// maxAttempts bounds the tries of one direct delivery.
	maxAttempts = 6
	// providerTTL is how long a provider read is reused.
	providerTTL = 30 * time.Second
	pruneEvery  = time.Hour
	// keep is how long sends and conversations are kept.
	keep = 90 * 24 * time.Hour

	// Bulk pacing: how often an import is checked, how long Qontak's upload
	// cooldown is waited out, and when a bulk send gives up.
	importPoll    = 10 * time.Second
	uploadBackoff = time.Minute
	bulkGiveUp    = 24 * time.Hour
)

// diedMidSend is why a delivery found marked in flight is failed rather
// than sent again.
const diedMidSend = "Panmail stopped while sending this message, so it may or may not have gone. " +
	"Panmail does not send it again on its own, which could deliver it twice; check with the provider before retrying"

// bulkSending is a bulk send's note while Qontak is being asked for the
// broadcast. Claimed again with it, the worker that asked died first.
const bulkSending = "asking Qontak for the broadcast"

// bulkDiedMidSend is why such a bulk send is failed rather than asked again.
const bulkDiedMidSend = "Panmail stopped while Qontak was taking the broadcast, so it may or may not have gone out. " +
	"Panmail does not ask again on its own, which could send it twice; check Qontak's broadcast log before sending again"

// retrySchedule is the wait before each retry. Retry-After from Qontak wins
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

// Worker sends queued direct deliveries and moves bulk sends along. One
// runs per instance; instances share the work through claims.
type Worker struct {
	repo    repositories.Repository
	gateway *Gateway
	events  *events
	limiter *ratelimit.Limiter
	now     func() time.Time
	trigger chan struct{}

	mu        sync.Mutex
	providers map[string]cachedProvider

	lastPrune time.Time
	checks    statusChecks
	// publicURL is this gateway's public base URL, for status callbacks of
	// an API that takes one per message (Twilio). Nil sends none.
	publicURL func() string
	// responses keeps what the providers answer; nil keeps nothing.
	responses responses.Saver
}

// SetResponses gives the worker where to keep what the providers answer.
func (w *Worker) SetResponses(s responses.Saver) { w.responses = s }

// keepAnswer keeps the answer to a send: a delivery's, or with "" for the
// delivery a whole broadcast's.
func (w *Worker) keepAnswer(ctx context.Context, p *entities.Provider, m *entities.Message, deliveryID string, got responses.Captured) {
	if w.responses == nil || !got.Any() {
		return
	}
	w.responses.Save(ctx, responses.Response{
		TenantID: m.TenantID, MessageID: m.ID, Subject: deliveryID,
		Kind: responses.KindSend, Channel: responses.ChannelWhatsApp, Source: p.Kind.Label(),
		HTTPStatus: got.Status, Body: got.Body, At: w.now().UTC(),
	})
}

// SetPublicURL gives the worker the gateway's public base URL, read at each
// send.
func (w *Worker) SetPublicURL(f func() string) { w.publicURL = f }

// statusURL is where Twilio should report a message's status, or "".
func (w *Worker) statusURL(p *entities.Provider) string {
	if p.Kind.Or0() != entities.KindTwilio || w.publicURL == nil {
		return ""
	}
	return StatusURL(w.publicURL(), p.ID)
}

// NewWorker builds the worker. notifier and subscribed may be nil, which
// raises no webhooks.
func NewWorker(repo repositories.Repository, gateway *Gateway, notifier Notifier, subscribed SubscribedFunc) *Worker {
	return &Worker{
		repo: repo, gateway: gateway, events: newEvents(notifier, subscribed),
		limiter: ratelimit.New(), now: time.Now, trigger: make(chan struct{}, 1),
		providers: map[string]cachedProvider{},
	}
}

// Trigger wakes the worker without waiting for the next tick.
func (w *Worker) Trigger() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

// ForgetProvider drops what the worker holds for a provider.
func (w *Worker) ForgetProvider(id string) {
	w.mu.Lock()
	delete(w.providers, id)
	w.mu.Unlock()
	w.limiter.Forget(id)
}

// Start runs until ctx ends.
func (w *Worker) Start(ctx context.Context) {
	// On its own goroutine: a slow broadcast log must not hold up sends.
	var checks sync.WaitGroup
	checks.Add(1)
	go func() {
		defer checks.Done()
		w.runStatusChecks(ctx)
	}()
	defer checks.Wait()
	ticker := time.NewTicker(workerInterval)
	defer ticker.Stop()
	for {
		for ctx.Err() == nil && w.RunOnce(ctx) >= batchSize {
		}
		if ctx.Err() == nil {
			w.RunBulk(ctx)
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
	if now.Sub(w.lastPrune) < pruneEvery {
		return
	}
	w.lastPrune = now
	if n, err := w.repo.Prune(ctx, now.Add(-keep)); err != nil {
		slog.Error("whatsapp: failed to prune history", "error", err)
	} else if n > 0 {
		slog.Info("whatsapp: pruned history", "rows", n)
	}
	w.mu.Lock()
	for id, c := range w.providers {
		if now.Sub(c.at) > providerTTL {
			delete(w.providers, id)
		}
	}
	w.mu.Unlock()
}

// provider reads a provider with its secret, through a short cache. nil
// means it was deleted.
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
	w.mu.Unlock()
	return p, nil
}

// RunOnce sends one batch of due direct deliveries and reports how many it
// claimed.
func (w *Worker) RunOnce(ctx context.Context) int {
	ds, err := w.repo.ClaimDue(ctx, w.now(), claimLease, batchSize)
	if err != nil {
		slog.Error("whatsapp: failed to claim deliveries", "error", err)
		return 0
	}
	if len(ds) == 0 {
		return 0
	}
	msgs := map[string]*entities.Message{}
	providers := map[string]*entities.Provider{}
	for _, d := range ds {
		if _, ok := msgs[d.MessageID]; !ok {
			m, err := w.repo.GetMessage(ctx, d.TenantID, d.MessageID)
			if err != nil {
				// The claims lapse and another pass picks them up.
				slog.Error("whatsapp: failed to read a send", "message_id", d.MessageID, "error", err)
				return len(ds)
			}
			msgs[d.MessageID] = m
		}
		if _, ok := providers[d.ProviderID]; !ok {
			p, err := w.provider(ctx, d.ProviderID)
			if err != nil {
				slog.Error("whatsapp: failed to read a provider", "provider_id", d.ProviderID, "error", err)
				return len(ds)
			}
			providers[d.ProviderID] = p
		}
	}

	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(concurrency, len(ds)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(ds) || ctx.Err() != nil {
					return
				}
				d := ds[i]
				w.deliverSafely(ctx, d, msgs[d.MessageID], providers[d.ProviderID])
			}
		})
	}
	wg.Wait()
	return len(ds)
}

// bodyValues orders a delivery's values by their place, {{1}} first.
func bodyValues(params map[string]string) []string {
	keys := make([]int, 0, len(params))
	for k := range params {
		if n, err := strconv.Atoi(k); err == nil {
			keys = append(keys, n)
		}
	}
	slices.Sort(keys)
	out := make([]string, len(keys))
	for i, n := range keys {
		out[i] = params[strconv.Itoa(n)]
	}
	return out
}

func messageExtras(m *entities.Message) extras {
	var ex extras
	if m.BulkParams != "" {
		_ = json.Unmarshal([]byte(m.BulkParams), &ex)
	}
	return ex
}

// deliverSafely is deliver with a panic contained to its delivery: the
// delivery fails on its own, rather than the process exiting and, once its
// claim lapses, exiting again on the same poisoned delivery.
func (w *Worker) deliverSafely(ctx context.Context, d *entities.Delivery, m *entities.Message, p *entities.Provider) {
	err := delivery.Guard(func() { w.deliver(ctx, d, m, p) })
	var pe *delivery.PanicError
	if !errors.As(err, &pe) {
		return
	}
	slog.Error("whatsapp: a delivery panicked; failing it", "delivery_id", d.ID, "panic", pe.Value, "stack", string(pe.Stack))
	_ = delivery.Guard(func() {
		d.HTTPStatus = 0
		w.settle(ctx, d, m, entities.OutcomeFailed, clip(fmt.Sprintf("internal error: %v", pe.Value)))
	})
}

func (w *Worker) deliver(ctx context.Context, d *entities.Delivery, m *entities.Message, p *entities.Provider) {
	switch {
	case p == nil:
		w.settle(ctx, d, m, entities.OutcomeFailed, "the WhatsApp provider was deleted")
		return
	case m == nil:
		w.settle(ctx, d, m, entities.OutcomeFailed, "the send was deleted")
		return
	case d.HTTPStatus == entities.HTTPInFlight:
		// The worker that was sending it died before it could write the
		// answer. Sending again could deliver it twice.
		d.Attempts++
		d.HTTPStatus = 0
		w.settle(ctx, d, m, entities.OutcomeFailed, diedMidSend)
		return
	case p.Health == entities.HealthUnhealthy:
		// Credentials Qontak refused: wait, without spending an attempt,
		// until a verification or an edit marks the provider healthy.
		d.Outcome, d.NextAttemptAt, d.UpdatedAt = entities.OutcomeRetrying, w.now().Add(retrySchedule[1]), w.now()
		if d.ErrorText == "" {
			d.ErrorText = "waiting: " + p.Kind.Label() + " refused the provider's credentials"
		}
		w.commit(ctx, d)
		return
	}
	drv, err := w.gateway.Driver(p)
	if err != nil {
		w.settle(ctx, d, m, entities.OutcomeFailed, clip(err.Error()))
		return
	}
	if !w.wait(ctx, p) {
		return
	}
	// Marked in flight, under the claim, just before the call: a claim
	// another instance took while this one waited for the rate limit is
	// not sent, and a crash during the call is seen as one on the next
	// pass instead of being sent again.
	if ok, err := w.repo.Begin(ctx, d, w.now()); err != nil || !ok {
		if err != nil {
			slog.Warn("whatsapp: could not mark a delivery in flight; leaving it for its claim to lapse", "delivery_id", d.ID, "error", err)
		}
		return
	}
	ex := messageExtras(m)
	var got responses.Captured
	b, err := drv.SendTemplate(responses.WithCapture(ctx, &got), p.ChannelIntegrationID, channels.TemplateSend{
		ToNumber: d.ToNumber, ToName: cmp.Or(d.ToName, d.ToNumber),
		TemplateID: m.TemplateID, TemplateName: m.TemplateName, Language: m.Language,
		Values: bodyValues(d.Params), Header: ex.Header, Buttons: ex.Buttons,
		StatusURL: w.statusURL(p),
	})
	// The call is over. What it came to is written even if shutdown has
	// begun: a dropped answer leaves the delivery marked in flight.
	cancelled := ctx.Err() != nil
	ctx = context.WithoutCancel(ctx)
	w.keepAnswer(ctx, p, m, d.ID, got)
	if cancelled && err != nil {
		if classify(err).retry {
			// Never left: put it back, unmarked, for the next pass.
			d.NextAttemptAt, d.UpdatedAt = w.now(), w.now()
			w.commit(ctx, d)
			return
		}
		// Shutting down mid-send: the answer is unknown, so it is not sent
		// again.
		d.Attempts++
		d.HTTPStatus = 0
		d.Outcome, d.ErrorText, d.UpdatedAt = entities.OutcomeFailed, unknownOutcome, w.now()
		if w.commit(ctx, d) {
			w.emitDelivery(ctx, d, m)
		}
		return
	}
	v := classify(err)
	now := w.now()
	d.Attempts++
	d.HTTPStatus = v.httpStatus
	d.UpdatedAt = now
	switch {
	case err == nil:
		d.Outcome, d.BroadcastID, d.ErrorText = entities.OutcomeAccepted, b.ID, ""
		if p.Health == entities.HealthUnhealthy {
			w.markHealthy(ctx, p)
		}
	case v.retry && d.Attempts < maxAttempts:
		d.Outcome, d.ErrorText = entities.OutcomeRetrying, v.text
		d.NextAttemptAt = now.Add(retryDelay(d.Attempts, v.retryAfter))
		if v.credential {
			w.markUnhealthy(ctx, p, v.text)
		}
	case v.retry:
		d.Outcome = entities.OutcomeFailed
		d.ErrorText = clip(fmt.Sprintf("gave up after %d attempts: %s", d.Attempts, v.text))
	default:
		d.Outcome, d.ErrorText = entities.OutcomeFailed, v.text
	}
	if w.commit(ctx, d) {
		w.emitDelivery(ctx, d, m)
	}
}

func (w *Worker) settle(ctx context.Context, d *entities.Delivery, m *entities.Message, o entities.Outcome, text string) {
	d.Outcome, d.ErrorText, d.UpdatedAt = o, text, w.now()
	if w.commit(ctx, d) {
		w.emitDelivery(ctx, d, m)
	}
}

// commit writes the attempt; false when another instance took the claim.
// A database blip is ridden out: an answer that is not written leaves the
// delivery in flight, and the next pass cannot know it went.
func (w *Worker) commit(ctx context.Context, d *entities.Delivery) bool {
	ok, err := delivery.Persist(ctx, func(ctx context.Context) (bool, error) { return w.repo.Finish(ctx, d) })
	if err != nil {
		slog.Error("whatsapp: failed to record a delivery", "delivery_id", d.ID, "error", err)
		return false
	}
	return ok
}

func (w *Worker) emitDelivery(ctx context.Context, d *entities.Delivery, m *entities.Message) {
	var ev panmailv1.WebhookTriggerEvent
	switch d.Outcome {
	case entities.OutcomeAccepted:
		ev = panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED
	case entities.OutcomeFailed:
		ev = panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_FAILED
	default:
		return
	}
	w.events.emit(ctx, d.TenantID, ev, deliveryEvent(d, m))
}

// wait holds a send until the provider's rate allows it. False when ctx
// ended first.
func (w *Worker) wait(ctx context.Context, p *entities.Provider) bool {
	rpm := p.Rate()
	limit := ratelimit.Limit{PerMinute: rpm, Burst: max(rpm/10, 1)}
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

func (w *Worker) markUnhealthy(ctx context.Context, p *entities.Provider, reason string) {
	if p.Health == entities.HealthUnhealthy {
		return
	}
	now := w.now().UTC()
	if err := w.repo.SetProviderHealth(ctx, p.ID, entities.HealthUnhealthy, now, reason); err != nil {
		slog.Error("whatsapp: failed to mark a provider unhealthy", "provider_id", p.ID, "error", err)
		return
	}
	w.ForgetProvider(p.ID)
	w.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY, ProviderHealthEvent{
		ProviderID: p.ID, ProviderName: p.Name, Channel: "WHATSAPP", Health: "UNHEALTHY", Since: now.Unix(), Reason: reason,
	})
}

func (w *Worker) markHealthy(ctx context.Context, p *entities.Provider) {
	now := w.now().UTC()
	if err := w.repo.SetProviderHealth(ctx, p.ID, entities.HealthHealthy, now, ""); err != nil {
		slog.Error("whatsapp: failed to mark a provider healthy", "provider_id", p.ID, "error", err)
		return
	}
	w.ForgetProvider(p.ID)
	w.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED, ProviderHealthEvent{
		ProviderID: p.ID, ProviderName: p.Name, Channel: "WHATSAPP", Health: "HEALTHY", Since: now.Unix(),
	})
	w.Trigger()
}

// --- bulk -------------------------------------------------------------------

// RunBulk moves claimed bulk sends one step: upload the contact list, wait
// for Qontak to import it, then make the broadcast.
func (w *Worker) RunBulk(ctx context.Context) {
	ms, err := w.repo.ClaimBulk(ctx, w.now(), bulkLease, bulkBatch)
	if err != nil {
		slog.Error("whatsapp: failed to claim bulk sends", "error", err)
		return
	}
	for _, m := range ms {
		if ctx.Err() != nil {
			return
		}
		w.stepBulk(ctx, m)
	}
}

func (w *Worker) stepBulk(ctx context.Context, m *entities.Message) {
	p, err := w.provider(ctx, m.ProviderID)
	if err != nil {
		slog.Error("whatsapp: failed to read a provider", "provider_id", m.ProviderID, "error", err)
		return
	}
	if p == nil {
		w.failBulk(ctx, m, "the WhatsApp provider was deleted")
		return
	}
	c, err := w.gateway.Client(p)
	if err != nil {
		w.failBulk(ctx, m, clip(err.Error()))
		return
	}
	if c == nil {
		w.failBulk(ctx, m, "broadcasts to a contact list go through Qontak only; this provider is "+p.Kind.Label())
		return
	}
	if m.BulkState == entities.BulkImporting && m.BulkError == bulkSending {
		w.failBulk(ctx, m, bulkDiedMidSend)
		return
	}
	now := w.now()
	if now.Sub(m.CreatedAt) > bulkGiveUp {
		w.failBulk(ctx, m, "gave up: Qontak did not take the contact list within a day")
		return
	}
	switch m.BulkState {
	case entities.BulkUpload:
		w.upload(ctx, c, p, m)
	case entities.BulkImporting:
		w.importing(ctx, c, p, m)
	default:
		w.release(ctx, m)
	}
}

// later puts a bulk send back with its next check at now+d.
func (w *Worker) later(ctx context.Context, m *entities.Message, d time.Duration, note string) {
	m.NextCheckAt, m.UpdatedAt = w.now().Add(d), w.now()
	if note != "" {
		m.BulkError = note
	}
	w.release(ctx, m)
}

func (w *Worker) release(ctx context.Context, m *entities.Message) bool {
	ok, err := delivery.Persist(ctx, func(ctx context.Context) (bool, error) { return w.repo.FinishBulk(ctx, m) })
	if err != nil {
		slog.Error("whatsapp: failed to record a bulk send", "message_id", m.ID, "error", err)
		return false
	}
	return ok
}

func (w *Worker) upload(ctx context.Context, c *qontak.Client, p *entities.Provider, m *entities.Message) {
	rs, err := w.repo.BulkRecipients(ctx, m.ID, 0)
	if err != nil {
		slog.Error("whatsapp: failed to read bulk recipients", "message_id", m.ID, "error", err)
		w.later(ctx, m, uploadBackoff, "")
		return
	}
	vars := 0
	for _, d := range rs {
		vars = max(vars, len(bodyValues(d.Params)))
	}
	cols := make([]string, vars)
	for i := range cols {
		cols[i] = "var_" + strconv.Itoa(i+1)
	}
	rows := make([]qontak.Recipient, len(rs))
	for i, d := range rs {
		vals := make(map[string]string, vars)
		for j, v := range bodyValues(d.Params) {
			vals["var_"+strconv.Itoa(j+1)] = v
		}
		rows[i] = qontak.Recipient{PhoneNumber: d.ToNumber, FullName: cmp.Or(d.ToName, d.ToNumber), Variables: vals}
	}
	csv, err := qontak.ContactListCSV(cols, rows)
	if err != nil {
		w.failBulk(ctx, m, clip(err.Error()))
		return
	}
	var got responses.Captured
	list, err := c.CreateContactList(responses.WithCapture(ctx, &got), bulkName(m), bytes.NewReader(csv))
	if err != nil {
		w.keepAnswer(ctx, p, m, "", got)
		v := classify(err)
		if v.credential {
			w.markUnhealthy(ctx, p, v.text)
		}
		if v.retry || v.unknown || v.httpStatus == 422 {
			// Qontak takes one upload per five minutes and one import at a
			// time per organization; a lost answer only risks a spare list.
			w.later(ctx, m, max(uploadBackoff, v.retryAfter), "waiting for Qontak: "+v.text)
			return
		}
		w.failBulk(ctx, m, "Qontak refused the contact list: "+v.text)
		return
	}
	m.ContactListID, m.BulkState, m.BulkError = list.ID, entities.BulkImporting, ""
	w.later(ctx, m, importPoll, "")
}

func (w *Worker) importing(ctx context.Context, c *qontak.Client, p *entities.Provider, m *entities.Message) {
	list, err := c.GetContactList(ctx, m.ContactListID)
	if err != nil {
		w.later(ctx, m, uploadBackoff, "waiting for Qontak: "+classify(err).text)
		return
	}
	if !list.Done() {
		w.later(ctx, m, importPoll, "")
		return
	}
	if list.Progress == qontak.ListFailure {
		w.failBulk(ctx, m, clip("Qontak could not import the contact list: "+rawJSON(list.ErrorMessages)))
		return
	}

	ex := messageExtras(m)
	vars := list.ContactVariables
	body := make([]qontak.BodyParam, 0, len(vars))
	for i := 1; ; i++ {
		col := "var_" + strconv.Itoa(i)
		if !slices.Contains(vars, col) {
			break
		}
		body = append(body, qontak.BodyParam{Key: strconv.Itoa(i), Value: col})
	}
	bb := qontak.BulkBroadcast{
		Name: bulkName(m), MessageTemplateID: m.TemplateID, ContactListID: m.ContactListID,
		ChannelIntegrationID: p.ChannelIntegrationID,
		Parameters: qontak.Parameters{
			Header: channels.QontakHeader(ex.Header), Body: body, Buttons: channels.QontakButtons(ex.Buttons),
		},
	}
	if !m.SendAt.IsZero() && m.SendAt.After(w.now()) {
		at := m.SendAt
		bb.ExecuteType, bb.SendAt = "specific", &at
	}
	m.BulkError = bulkSending
	if ok, err := w.repo.NoteBulk(ctx, m, w.now()); err != nil || !ok {
		if err != nil {
			slog.Warn("whatsapp: could not note a bulk send; leaving it for its claim to lapse", "message_id", m.ID, "error", err)
		}
		return
	}
	var got responses.Captured
	b, err := c.SendBulk(responses.WithCapture(ctx, &got), bb)
	// Qontak answered, or the call failed: either is written even if
	// shutdown has begun.
	ctx = context.WithoutCancel(ctx)
	w.keepAnswer(ctx, p, m, "", got)
	if err != nil {
		v := classify(err)
		if v.credential {
			w.markUnhealthy(ctx, p, v.text)
		}
		if v.retry {
			w.later(ctx, m, max(uploadBackoff, v.retryAfter), "waiting for Qontak: "+v.text)
			return
		}
		w.failBulk(ctx, m, "Qontak refused the broadcast: "+v.text)
		return
	}
	m.BroadcastID, m.BulkState, m.BulkError = b.ID, entities.BulkSent, ""
	m.UpdatedAt = w.now()
	if !w.release(ctx, m) {
		return
	}
	if err := delivery.PersistErr(ctx, func(ctx context.Context) error {
		return w.repo.SettleBulk(ctx, m.ID, entities.OutcomeAccepted, b.ID, "", w.now())
	}); err != nil {
		slog.Error("whatsapp: failed to settle a bulk send", "message_id", m.ID, "error", err)
	}
	w.events.emit(ctx, m.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_ACCEPTED, bulkEvent(m, "ACCEPTED"))
}

func (w *Worker) failBulk(ctx context.Context, m *entities.Message, text string) {
	m.BulkState, m.BulkError, m.UpdatedAt = entities.BulkFailed, clip(text), w.now()
	if !w.release(ctx, m) {
		return
	}
	if err := delivery.PersistErr(ctx, func(ctx context.Context) error {
		return w.repo.SettleBulk(ctx, m.ID, entities.OutcomeFailed, "", m.BulkError, w.now())
	}); err != nil {
		slog.Error("whatsapp: failed to settle a bulk send", "message_id", m.ID, "error", err)
	}
	w.events.emit(ctx, m.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_FAILED, bulkEvent(m, "FAILED"))
}

func bulkEvent(m *entities.Message, outcome string) SendEvent {
	return SendEvent{
		MessageID: m.ID, ProviderID: m.ProviderID, Mode: "BULK", TemplateName: m.TemplateName,
		Recipients: m.Recipients, Outcome: outcome, BroadcastID: m.BroadcastID,
		ErrorMessage: m.BulkError, Metadata: m.Metadata,
	}
}

// bulkName is the label Qontak shows for a bulk send's list and broadcast.
func bulkName(m *entities.Message) string {
	if m.Name != "" {
		return m.Name
	}
	return "Panmail " + m.TemplateName + " " + m.ID[:8]
}
