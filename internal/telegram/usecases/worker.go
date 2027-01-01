package usecases

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/ratelimit"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/telegram/botapi"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
)

const (
	workerInterval = 2 * time.Second
	// batchSize is how many deliveries one claim takes.
	batchSize = 100
	// concurrency is how many sends run at once; each bot's rate binds
	// first.
	concurrency = 8
	// claimLease is how long a claim holds before another instance may take
	// the delivery over. Begin renews it just before each call, so a batch
	// that waits on the rate limit does not lose it.
	claimLease = 2 * time.Minute
	// maxAttempts bounds the tries of one delivery.
	maxAttempts = 6
	// botTTL is how long a bot read is reused.
	botTTL     = 30 * time.Second
	pruneEvery = time.Hour
	// keep is how long sends and the inbox are kept.
	keep = 90 * 24 * time.Hour
	// maxFileIDs bounds the worker's memory of uploaded files.
	maxFileIDs = 10_000
)

// retrySchedule is the wait before each retry. Telegram's retry_after wins
// when it is longer.
var retrySchedule = [...]time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

func retryDelay(attempts int, retryAfter time.Duration) time.Duration {
	i := min(max(attempts-1, 0), len(retrySchedule)-1)
	return max(retrySchedule[i], retryAfter)
}

type cachedBot struct {
	b  *entities.Bot
	at time.Time
}

// fileLock serialises the first upload of a send's file, so its other
// deliveries reuse Telegram's id instead of uploading it again.
type fileLock struct {
	mu   sync.Mutex
	refs int
}

// Worker sends queued deliveries. One runs per instance; instances share
// the work through claims.
type Worker struct {
	repo    repositories.Repository
	gateway *Gateway
	events  *events
	limiter *ratelimit.Limiter
	now     func() time.Time
	newID   func() string
	trigger chan struct{}

	mu      sync.Mutex
	bots    map[string]cachedBot
	locks   map[string]*fileLock
	fileIDs map[string]string

	lastPrune time.Time

	// responses keeps what the provider answers; nil keeps nothing.
	responses responses.Saver
}

// SetResponses gives the worker where to keep what the provider answers.
func (w *Worker) SetResponses(s responses.Saver) { w.responses = s }

// NewWorker builds the worker. notifier and subscribed may be nil, which
// raises no webhooks.
func NewWorker(repo repositories.Repository, gateway *Gateway, notifier Notifier, subscribed SubscribedFunc) *Worker {
	return &Worker{
		repo: repo, gateway: gateway, events: newEvents(notifier, subscribed),
		limiter: ratelimit.New(), now: time.Now, newID: func() string { return uuid.New().String() },
		trigger: make(chan struct{}, 1),
		bots:    map[string]cachedBot{}, locks: map[string]*fileLock{}, fileIDs: map[string]string{},
	}
}

// Trigger wakes the worker without waiting for the next tick.
func (w *Worker) Trigger() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

// ForgetBot drops what the worker holds for a bot.
func (w *Worker) ForgetBot(id string) {
	w.mu.Lock()
	delete(w.bots, id)
	w.mu.Unlock()
	w.limiter.Forget(id)
}

// Start runs until ctx ends.
func (w *Worker) Start(ctx context.Context) {
	ticker := time.NewTicker(workerInterval)
	defer ticker.Stop()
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
	if now.Sub(w.lastPrune) < pruneEvery {
		return
	}
	w.lastPrune = now
	if n, err := w.repo.Prune(ctx, now.Add(-keep), now.Add(-mediaKeep)); err != nil {
		slog.Error("telegram: failed to prune history", "error", err)
	} else if n > 0 {
		slog.Info("telegram: pruned history", "rows", n)
	}
	w.mu.Lock()
	for id, c := range w.bots {
		if now.Sub(c.at) > botTTL {
			delete(w.bots, id)
		}
	}
	if len(w.fileIDs) > maxFileIDs {
		clear(w.fileIDs)
	}
	w.mu.Unlock()
}

// bot reads a bot with its token, through a short cache. nil means it was
// deleted.
func (w *Worker) bot(ctx context.Context, id string) (*entities.Bot, error) {
	now := w.now()
	w.mu.Lock()
	c, ok := w.bots[id]
	w.mu.Unlock()
	if ok && now.Sub(c.at) < botTTL {
		return c.b, nil
	}
	b, err := w.repo.BotByID(ctx, id)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.bots[id] = cachedBot{b: b, at: now}
	w.mu.Unlock()
	return b, nil
}

// RunOnce sends one batch of due deliveries and reports how many it
// claimed.
func (w *Worker) RunOnce(ctx context.Context) int {
	ds, err := w.repo.ClaimDue(ctx, w.now(), claimLease, batchSize)
	if err != nil {
		slog.Error("telegram: failed to claim deliveries", "error", err)
		return 0
	}
	if len(ds) == 0 {
		return 0
	}
	msgs := map[string]*entities.Message{}
	bots := map[string]*entities.Bot{}
	for _, d := range ds {
		if _, ok := msgs[d.MessageID]; !ok {
			m, err := w.repo.GetMessage(ctx, d.TenantID, d.MessageID)
			if err != nil {
				// The claims lapse and another pass picks them up.
				slog.Error("telegram: failed to read a send", "message_id", d.MessageID, "error", err)
				return len(ds)
			}
			msgs[d.MessageID] = m
		}
		if _, ok := bots[d.BotID]; !ok {
			b, err := w.bot(ctx, d.BotID)
			if err != nil {
				slog.Error("telegram: failed to read a bot", "bot_id", d.BotID, "error", err)
				return len(ds)
			}
			bots[d.BotID] = b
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
				w.guard(ctx, d, func() { w.deliver(ctx, d, msgs[d.MessageID], bots[d.BotID]) })
			}
		})
	}
	wg.Wait()
	return len(ds)
}

// guard turns a panic in one delivery into a failed delivery, so one bad
// item does not stop the instance.
func (w *Worker) guard(ctx context.Context, d *entities.Delivery, f func()) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("telegram: a delivery panicked", "delivery_id", d.ID, "panic", r)
			d.Failure = entities.FailureUnknown
			d.Outcome, d.ErrorText, d.UpdatedAt = entities.OutcomeFailed, "internal error; "+unknownOutcome, w.now()
			w.commit(ctx, d)
		}
	}()
	f()
}

func (w *Worker) deliver(ctx context.Context, d *entities.Delivery, m *entities.Message, b *entities.Bot) {
	switch {
	case !d.SendingAt.IsZero():
		// A call began and its instance stopped before it was recorded.
		d.Failure = entities.FailureUnknown
		w.settle(ctx, d, m, entities.OutcomeFailed, unknownOutcome)
		return
	case b == nil:
		w.settle(ctx, d, m, entities.OutcomeFailed, "the Telegram bot was deleted")
		return
	case m == nil:
		w.settle(ctx, d, m, entities.OutcomeFailed, "the send was deleted")
		return
	case b.Health == entities.HealthUnhealthy:
		// A token Telegram refused: wait, without spending an attempt,
		// until a verification or a new token marks the bot healthy.
		d.Outcome, d.NextAttemptAt, d.UpdatedAt = entities.OutcomeRetrying, w.now().Add(retrySchedule[2]), w.now()
		if d.ErrorText == "" {
			d.ErrorText = "waiting: Telegram refused the bot's token"
		}
		w.commit(ctx, d)
		return
	}
	c, err := w.gateway.Client(b)
	if err != nil {
		d.Failure = entities.FailureBadRequest
		w.settle(ctx, d, m, entities.OutcomeFailed, clip(err.Error()))
		return
	}
	if !w.wait(ctx, b) {
		return
	}
	var got responses.Captured
	sent, err := w.send(responses.WithCapture(ctx, &got), c, d, m)
	if err == errClaimLost {
		return
	}
	// The answer is written whatever happens to ctx: a result left
	// unwritten lets the claim lapse and the message go twice.
	wctx := context.WithoutCancel(ctx)
	if w.responses != nil && got.Any() {
		w.responses.Save(wctx, responses.Response{
			TenantID: d.TenantID, MessageID: d.MessageID, Subject: d.ID,
			Kind: responses.KindSend, Channel: responses.ChannelTelegram, Source: "Telegram",
			HTTPStatus: got.Status, Body: got.Body, At: w.now().UTC(),
		})
	}
	v := classify(err)
	if err != nil && ctx.Err() != nil && !v.retry {
		v = verdict{unknown: true, failure: entities.FailureUnknown, text: unknownOutcome}
	}
	now := w.now()
	d.Attempts++
	d.HTTPStatus = v.httpStatus
	d.UpdatedAt = now
	switch {
	case err == nil:
		d.Outcome, d.Failure, d.ErrorText = entities.OutcomeSent, entities.FailureNone, ""
		d.TelegramMessageID, d.SentAt = sent.MessageID, now
		if b.Health == entities.HealthUnhealthy {
			w.markHealthy(wctx, b)
		}
	case v.migrateTo != 0:
		from := d.ChatID
		d.ChatID = fmt.Sprint(v.migrateTo)
		d.Outcome, d.ErrorText, d.NextAttemptAt = entities.OutcomeRetrying, v.text, now
		if err := w.repo.MoveChat(wctx, b.ID, from, d.ChatID); err != nil {
			slog.Error("telegram: failed to follow a group to its supergroup", "bot_id", b.ID, "error", err)
		}
	case v.retry && d.Attempts < maxAttempts:
		d.Outcome, d.ErrorText = entities.OutcomeRetrying, v.text
		d.NextAttemptAt = now.Add(retryDelay(d.Attempts, v.retryAfter))
		if v.credential {
			w.markUnhealthy(wctx, b, v.text)
		}
	case v.retry:
		d.Outcome, d.Failure = entities.OutcomeFailed, entities.FailureGaveUp
		d.ErrorText = clip(fmt.Sprintf("gave up after %d attempts: %s", d.Attempts, v.text))
	default:
		d.Outcome, d.Failure, d.ErrorText = entities.OutcomeFailed, v.failure, v.text
	}
	if !w.commit(wctx, d) {
		return
	}
	switch {
	case err == nil:
		w.recordSent(wctx, d, m, sent)
	case (d.Failure == entities.FailureBlocked || d.Failure == entities.FailureDeactivated) && !strings.HasPrefix(d.ChatID, "@"):
		w.recordBlocked(wctx, d)
	}
	w.emitDelivery(wctx, d, m)
}

var errClaimLost = fmt.Errorf("telegram: claim lost")

// send makes the call: the send's file goes up once, and its other
// deliveries use the id Telegram gave it.
func (w *Worker) send(ctx context.Context, c *botapi.Client, d *entities.Delivery, m *entities.Message) (*botapi.Message, error) {
	o := outgoing(d.ChatID, m.Content)
	if m.Content.MediaID == "" {
		return w.call(ctx, c, d, o)
	}
	if id := w.fileID(m); id != "" {
		o.FileID = id
		return w.call(ctx, c, d, o)
	}
	unlock := w.lockFile(m.ID)
	defer unlock()
	if id := w.fileID(m); id != "" {
		o.FileID = id
		return w.call(ctx, c, d, o)
	}
	md, err := w.repo.GetMedia(ctx, m.TenantID, m.Content.MediaID, true)
	if err != nil {
		return nil, &botapi.TransportError{Method: "read file", Dial: true, Err: err}
	}
	if md == nil {
		return nil, &botapi.ValidationError{Reason: "the uploaded file was removed (files are kept 7 days); upload it again"}
	}
	if md.FileID != "" {
		o.FileID = md.FileID
	} else {
		o.Upload = &botapi.Upload{Name: md.FileName, ContentType: md.ContentType, Content: md.Content}
	}
	sent, err := w.call(ctx, c, d, o)
	if err == nil && o.Upload != nil {
		if f, ok := sent.File(); ok && f.FileID != "" {
			w.rememberFile(context.WithoutCancel(ctx), m, md.ID, f.FileID)
		}
	}
	return sent, err
}

// call renews the claim, marks the call under way, and makes it.
func (w *Worker) call(ctx context.Context, c *botapi.Client, d *entities.Delivery, o botapi.Outgoing) (*botapi.Message, error) {
	ok, err := w.repo.Begin(ctx, d, w.now())
	if err != nil {
		// Never left: the claim lapses and another pass sends it.
		slog.Error("telegram: failed to start a delivery", "delivery_id", d.ID, "error", err)
		return nil, errClaimLost
	}
	if !ok {
		return nil, errClaimLost
	}
	return c.Send(ctx, o)
}

func (w *Worker) fileID(m *entities.Message) string {
	if m.FileID != "" {
		return m.FileID
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fileIDs[m.ID]
}

func (w *Worker) lockFile(messageID string) func() {
	w.mu.Lock()
	l := w.locks[messageID]
	if l == nil {
		l = &fileLock{}
		w.locks[messageID] = l
	}
	l.refs++
	w.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		w.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(w.locks, messageID)
		}
		w.mu.Unlock()
	}
}

func (w *Worker) rememberFile(ctx context.Context, m *entities.Message, mediaID, fileID string) {
	w.mu.Lock()
	w.fileIDs[m.ID] = fileID
	w.mu.Unlock()
	if err := w.repo.SetMessageFileID(ctx, m.ID, fileID); err != nil {
		slog.Error("telegram: failed to record a file id", "message_id", m.ID, "error", err)
	}
	if err := w.repo.SetMediaFileID(ctx, mediaID, fileID); err != nil {
		slog.Error("telegram: failed to record a file id", "media_id", mediaID, "error", err)
	}
}

// recordSent adds a sent message to its chat's history.
func (w *Worker) recordSent(ctx context.Context, d *entities.Delivery, m *entities.Message, sent *botapi.Message) {
	cm := &entities.ChatMessage{
		ID: w.newID(), TenantID: d.TenantID, ExternalID: fmt.Sprint(sent.MessageID),
		TelegramMessageID: sent.MessageID, Direction: entities.DirectionOutbound,
		Type: m.Content.Type, Text: m.Content.Text, FileName: m.FileName,
		DeliveryID: d.ID, Outcome: entities.OutcomeSent, CreatedAt: d.SentAt, UpdatedAt: d.SentAt,
	}
	if f, ok := sent.File(); ok {
		cm.FileID, cm.MimeType, cm.FileSize = f.FileID, f.MimeType, f.FileSize
		if cm.FileName == "" {
			cm.FileName = f.FileName
		}
	}
	chat := repositories.ChatInfo{
		TenantID: d.TenantID, BotID: d.BotID, ConversationID: w.newID(),
		ChatID: sent.Chat.Key(), ChatType: sent.Chat.Type, Title: sent.Chat.Label(), Username: sent.Chat.Username,
	}
	if chat.Title == "" {
		chat.Title = d.ChatName
	}
	if _, _, err := w.repo.RecordMessage(ctx, chat, cm); err != nil {
		slog.Error("telegram: failed to add a sent message to its chat", "delivery_id", d.ID, "error", err)
	}
}

// recordBlocked notes in the inbox that the bot can no longer write to a
// chat it knew.
func (w *Worker) recordBlocked(ctx context.Context, d *entities.Delivery) {
	chat := repositories.ChatInfo{
		TenantID: d.TenantID, BotID: d.BotID, ConversationID: w.newID(), ChatID: d.ChatID, Title: d.ChatName,
	}
	before, after, err := w.repo.SetMemberStatus(ctx, chat, entities.MemberKicked, w.now().UTC())
	if err != nil {
		slog.Error("telegram: failed to record a blocked chat", "delivery_id", d.ID, "error", err)
		return
	}
	if before == nil || !before.Blocked() {
		w.emitChatStatus(ctx, d.BotID, before, after, 0, "")
	}
}

func (w *Worker) settle(ctx context.Context, d *entities.Delivery, m *entities.Message, o entities.Outcome, text string) {
	d.Outcome, d.ErrorText, d.UpdatedAt = o, text, w.now()
	if w.commit(ctx, d) {
		w.emitDelivery(ctx, d, m)
	}
}

// commit writes the attempt, through a brief database blip; false when
// another instance took the claim.
func (w *Worker) commit(ctx context.Context, d *entities.Delivery) bool {
	ctx = context.WithoutCancel(ctx)
	var err error
	for i := range 3 {
		var ok bool
		if ok, err = w.repo.Finish(ctx, d); err == nil {
			return ok
		}
		time.Sleep(time.Duration(i+1) * 200 * time.Millisecond)
	}
	slog.Error("telegram: failed to record a delivery", "delivery_id", d.ID, "error", err)
	return false
}

func (w *Worker) emitDelivery(ctx context.Context, d *entities.Delivery, m *entities.Message) {
	var ev panmailv1.WebhookTriggerEvent
	switch d.Outcome {
	case entities.OutcomeSent:
		ev = panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_SENT
	case entities.OutcomeFailed:
		ev = panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_FAILED
	default:
		return
	}
	w.events.emit(ctx, d.TenantID, ev, deliveryEvent(d, m))
}

func (w *Worker) emitChatStatus(ctx context.Context, botID string, before, after *entities.Conversation, byID int64, byName string) {
	if after == nil {
		return
	}
	e := ChatStatusEvent{
		BotID: botID, ConversationID: after.ID, ChatID: after.ChatID, ChatType: after.ChatType,
		ChatTitle: after.Title, NewStatus: after.MemberStatus, Blocked: after.Blocked(),
		ByID: byID, ByName: byName, ChangeAt: w.now().Unix(),
	}
	if before != nil {
		e.OldStatus = before.MemberStatus
	}
	w.events.emit(ctx, after.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_TELEGRAM_CHAT_STATUS, e)
}

// wait holds a send until the bot's rate allows it. False when ctx ended
// first.
func (w *Worker) wait(ctx context.Context, b *entities.Bot) bool {
	rps := b.Rate()
	limit := ratelimit.Limit{PerMinute: rps * 60, Burst: rps}
	for {
		ok, after := w.limiter.Allow(b.ID, limit, 1)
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

func (w *Worker) markUnhealthy(ctx context.Context, b *entities.Bot, reason string) {
	if b.Health == entities.HealthUnhealthy {
		return
	}
	now := w.now().UTC()
	if err := w.repo.SetBotHealth(ctx, b.ID, entities.HealthUnhealthy, now, reason); err != nil {
		slog.Error("telegram: failed to mark a bot unhealthy", "bot_id", b.ID, "error", err)
		return
	}
	w.ForgetBot(b.ID)
	w.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY, BotHealthEvent{
		ProviderID: b.ID, ProviderName: b.Name, Channel: "TELEGRAM", Health: "UNHEALTHY", Since: now.Unix(), Reason: reason,
	})
}

func (w *Worker) markHealthy(ctx context.Context, b *entities.Bot) {
	now := w.now().UTC()
	if err := w.repo.SetBotHealth(ctx, b.ID, entities.HealthHealthy, now, ""); err != nil {
		slog.Error("telegram: failed to mark a bot healthy", "bot_id", b.ID, "error", err)
		return
	}
	w.emitRecovered(ctx, b)
}

// emitRecovered raises PROVIDER_RECOVERED for a bot already marked healthy
// and wakes the sends that waited on it.
func (w *Worker) emitRecovered(ctx context.Context, b *entities.Bot) {
	w.ForgetBot(b.ID)
	w.events.emit(ctx, b.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED, BotHealthEvent{
		ProviderID: b.ID, ProviderName: b.Name, Channel: "TELEGRAM", Health: "HEALTHY", Since: w.now().UTC().Unix(),
	})
	w.Trigger()
}
