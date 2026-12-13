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
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"github.com/gsoultan/panmail/internal/email/repositories/stores"
	suppressionusecases "github.com/gsoultan/panmail/internal/suppression/usecases"
	tenantusecases "github.com/gsoultan/panmail/internal/tenant/usecases"
	"github.com/gsoultan/panmail/pkg/cache"
	"github.com/gsoultan/panmail/pkg/emailutil"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	outboxBatchSize    = 500
	outboxConcurrency  = 200
	bookkeepingTimeout = 10 * time.Second
	retryPatternTTL    = time.Minute

	// Short and few: this runs after a send, and the lease is the backstop.
	// The point is to ride out a blip, not to block a worker.
	bookkeepingAttempts = 3
	bookkeepingBackoff  = 200 * time.Millisecond

	// How long a send that is already in progress gets to finish after
	// shutdown begins. Long enough for an SMTP exchange that has started, and
	// short enough to sit inside both the worker drain timeout and a default
	// Kubernetes termination grace period — a drain that outlasts either is
	// not a drain, it is a SIGKILL with extra steps.
	drainGrace = 10 * time.Second
)

var defaultRetryPattern = []string{"5m", "15m", "30m", "1h", "3h", "6h", "12h", "24h"}

type QueueWorker interface {
	Start(ctx context.Context)
	Trigger()

	// SetRetention configures how long a permanently failed message is kept
	// before the worker prunes it. Zero, the default, disables pruning.
	SetRetention(d time.Duration)

	// SetRetryPatternSource installs the source of the deployment-wide backoff
	// schedule. Called during wiring, before the worker starts.
	SetRetryPatternSource(src RetryPatternSource)
}

type queueWorker struct {
	// How long a permanently failed message is kept, in nanoseconds. Zero
	// disables pruning, which is what a deployment that has not configured it
	// gets — deleting someone's delivery history because a default said so
	// would be worse than the table growing.
	//
	// Atomic because the retention worker rewrites it whenever an
	// administrator saves the settings page, while this worker is reading it
	// between batches.
	retention atomic.Int64
	lastPrune time.Time

	outboxRepo         stores.OutboxRepository
	emailUsecase       SendEmailUsecase
	suppressionUsecase suppressionusecases.ManageSuppressionsUsecase
	tenantUsecase      tenantusecases.TenantUsecase
	interval           time.Duration
	trigger            chan struct{}

	retryPatterns *cache.TTLCache[[]string]

	// lease and leaseRenewEvery are messageLease and leaseRenewEvery, held
	// here so a test can run the renewal on a timescale it can wait for.
	lease           time.Duration
	leaseRenewEvery time.Duration

	// Where the deployment-wide backoff schedule comes from. Read on use
	// rather than captured at construction: it lives in the database now, so a
	// change saved on the settings page reaches this worker — on any instance —
	// without a restart. Nil means the compiled default.
	retryPatternSource RetryPatternSource
}

// RetryPatternSource supplies the deployment-wide backoff schedule.
//
// Narrow on purpose so the worker cannot write settings, and so a test can
// supply a pattern without a database. system_settings.Provider satisfies it.
type RetryPatternSource interface {
	RetryPattern() []string
}

func NewQueueWorker(
	outboxRepo stores.OutboxRepository,
	emailUsecase SendEmailUsecase,
	suppressionUsecase suppressionusecases.ManageSuppressionsUsecase,
	tenantUsecase tenantusecases.TenantUsecase,
	interval time.Duration,
) QueueWorker {
	w := &queueWorker{
		outboxRepo:         outboxRepo,
		emailUsecase:       emailUsecase,
		suppressionUsecase: suppressionUsecase,
		tenantUsecase:      tenantUsecase,
		interval:           interval,
		trigger:            make(chan struct{}, 1),
		retryPatterns:      cache.New[[]string](retryPatternTTL),
		lease:              messageLease,
		leaseRenewEvery:    leaseRenewEvery,
	}

	return w
}

func (w *queueWorker) Trigger() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

func (w *queueWorker) Start(ctx context.Context) {
	slog.Info("queue worker started", "interval", w.interval)
	defer slog.Info("queue worker stopped")

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		count := w.processPending(ctx)

		// A full batch means more is waiting; go again without pausing.
		if count >= outboxBatchSize {
			continue
		}

		// Only once the queue is drained, and at most hourly. Pruning is
		// housekeeping: it must never delay a message, and running it on the
		// send tick would issue a delete scan every few seconds for a table
		// that changes by the day.
		w.pruneIfDue(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.trigger:
		}
	}
}

func (w *queueWorker) processPending(ctx context.Context) int {
	claimedAt := time.Now()
	emails, err := w.outboxRepo.ClaimPending(ctx, outboxBatchSize, w.lease)
	if err != nil {
		slog.Error("failed to claim pending outbox emails", "error", err)
		return 0
	}
	for _, e := range emails {
		e.ClaimedAt = claimedAt
	}

	count := len(emails)
	if count == 0 {
		return 0
	}

	if debugLogging(ctx) {
		slog.Debug("queue worker processing batch", "count", count)
	}

	// A send that has started must be allowed to finish.
	//
	// Shutting down used to cancel this context, which cancelled every send
	// with it — mid-SMTP, mid-conversation with a provider. A deploy signalled
	// while the queue was busy cut off everything in flight: measured at 188
	// messages abandoned and 184 more deferred out of one signal. Nothing was
	// lost, because the lease brings a claimed row back, but the cost is worse
	// than a delay. A send cancelled after DATA was accepted and before the
	// reply arrived has been delivered, and panmail cannot know it, so it goes
	// out again. Every deploy was a chance to send the same email twice.
	//
	// So the batch runs on a context shutdown does not reach, with a bounded
	// grace once it starts: in-flight sends finish, and anything still going
	// after that is cut rather than holding the process open.
	batchCtx, cancelBatch := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelBatch()
	stopDrainTimer := context.AfterFunc(ctx, func() {
		slog.Info("draining in-flight sends before shutdown", "grace", drainGrace)
		time.AfterFunc(drainGrace, cancelBatch)
	})
	defer stopDrainTimer()

	// Deliberately the parent context that stops new starts, not the batch
	// one: a message that has not started has not been attempted, so dropping
	// it risks nothing. It stays claimed, the lease expires, and it is picked
	// up again. Waiting for the whole batch would turn every shutdown into a
	// full drain of 500 messages.
	//
	// A message waiting its turn is not holding its lease alive. If the wait
	// outlasts it, another replica may claim the message, and processEmail
	// finds that out before sending -- see holdLease.
	drainBatch(ctx, count, outboxConcurrency, func(i int) {
		w.processClaimed(batchCtx, emails[i])
	})

	return count
}

// drainBatch runs process for 0..n-1 on at most workers goroutines, and
// returns once every started call has finished. Once stop is done, no new
// call starts.
//
// A fixed set of workers rather than a goroutine per message parked on a
// semaphore: 500 claimed rows used to be 500 goroutines, 300 of them only
// waiting, each with its stack.
func drainBatch(stop context.Context, n, workers int, process func(i int)) {
	workers = min(workers, n)
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for stop.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				process(i)
			}
		}()
	}
	wg.Wait()
}

// processClaimed runs one message with its own panic guard, so a panic costs
// that message and not the worker draining the rest of the batch.
func (w *queueWorker) processClaimed(ctx context.Context, email *entities.OutboxEmail) {
	defer recoverEmail(email.ID)
	w.processEmail(ctx, email)
}

// recoverEmail keeps one malformed message from taking the process down. An
// unrecovered panic in any goroutine terminates the whole gateway.
func recoverEmail(id string) {
	if r := recover(); r != nil {
		slog.Error("recovered from panic while processing outbox email", "id", id, "panic", r)
	}
}

func (w *queueWorker) processEmail(ctx context.Context, e *entities.OutboxEmail) {
	// Before anything else, including the delete of a row that cannot be
	// read: none of it is this worker's to do unless the claim still is.
	lease, ok := w.holdLease(ctx, e)
	if !ok {
		return
	}
	defer lease.release()

	// No deadline for the message as a whole. It used to have 30 seconds,
	// shared by the pacing wait and one SMTP transaction per recipient in
	// turn, so a message to more than a few dozen slow recipients could never
	// be delivered in one pass. The send path bounds each attempt instead; a
	// message runs as long as its recipients take, and holdLease keeps its
	// claim for that long.
	sendCtx := lease.ctx

	if debugLogging(ctx) {
		slog.Debug("worker processing email", "id", e.ID, "tenant_id", e.TenantID, "retry_count", e.RetryCount)
	}

	var req panmailv1.SendEmailRequest
	if err := protojson.Unmarshal(e.Request, &req); err != nil {
		slog.Error("failed to unmarshal outbox email request", "error", err, "id", e.ID)
		w.deleteOutbox(ctx, e.ID)
		return
	}

	sendCtx = context.WithValue(sendCtx, SkipOutboxKey, true)
	sendCtx = context.WithValue(sendCtx, MessageIDKey, e.ID)

	// A panic in the send is this message's failure, not the process's.
	// Recovered further up and nothing else, the row was left claimed with
	// no attempt charged, so after every lease it panicked again: a poison
	// message that never left the outbox.
	var (
		res *panmailv1.SendEmailResponse
		err error
	)
	if perr := delivery.Guard(func() { res, err = w.emailUsecase.SendEmail(sendCtx, e.TenantID, &req) }); perr != nil {
		var pe *delivery.PanicError
		if errors.As(perr, &pe) {
			slog.Error("sending an outbox message panicked; failing it", "id", e.ID, "panic", pe.Value, "stack", string(pe.Stack))
		}
		res, err = nil, &SendPanickedError{Value: fmt.Sprint(pe.Value)}
	}

	// Another worker owns the message now. Whatever this pass did is in the
	// event history it will read, and settling the row from here would
	// overwrite its claim -- so this worker writes nothing.
	if lease.lost.Load() {
		slog.Warn("not settling an outbox message whose claim was lost", "id", e.ID, "send_error", err)
		return
	}

	if err == nil && res != nil {
		if debugLogging(ctx) {
			slog.Debug("email sent successfully from worker", "id", e.ID)
		}
		w.deleteOutbox(ctx, e.ID)
		return
	}
	if err == nil {
		err = fmt.Errorf("send returned no result")
	}

	w.handleFailure(ctx, e, &req, err)
}

// handleFailure decides whether to retry, and records the outcome. Bookkeeping
// runs on a context derived from the worker's, not from the send's — the send
// context may already have timed out, and losing the status write would leave
// the row claimed-then-abandoned and resent forever.
func (w *queueWorker) handleFailure(ctx context.Context, e *entities.OutboxEmail, req *panmailv1.SendEmailRequest, sendErr error) {
	bookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	defer cancel()

	// Paced is not failed. The message was never attempted -- it was told its
	// turn at a ceiling is later -- so it keeps its retry count, records no
	// event, and is not classified. Counting it as an attempt would let a large
	// backlog exhaust the retry schedule on pacing alone and fail mail that
	// nothing was wrong with.
	var paced *DeliveryPacedError
	if errors.As(sendErr, &paced) {
		w.reschedulePaced(bookCtx, e, paced.RetryAfter)
		return
	}

	// A pass that failed for some recipients is judged recipient by recipient.
	// Classifying it as a whole recorded one recipient's hard bounce against
	// every co-recipient -- and suppressed them all.
	var perRecipient *RecipientFailuresError
	if errors.As(sendErr, &perRecipient) {
		w.handleRecipientFailures(bookCtx, e, req, perRecipient)
		return
	}

	slog.Warn("email delivery attempt failed", "id", e.ID, "error", sendErr)

	e.RetryCount++
	e.UpdatedAt = time.Now()
	e.LastError = sendErr.Error()

	classification := emailutil.ClassifyError(e.LastError)

	// The classifier reads the message, and it cannot tell a refusal that will
	// change from one that will not. A domain refusal read as retryable, so it
	// went round the whole default schedule -- eight retries over roughly two
	// days -- failing identically each time. A refusal that says it is
	// permanent is taken at its word, from the error itself rather than its
	// text, so rewording it cannot quietly turn the retries back on.
	var permanent permanentRefusal
	if errors.As(sendErr, &permanent) {
		classification.Retryable = false
		// A refusal is panmail declining to send, not a mail server bouncing
		// the message, so it is recorded as REJECTED whatever its text happens
		// to match. Left to the classifier, a missing template read as BOUNCED
		// and counted towards every recipient's bounce rate, and the tenant's
		// webhook heard MAIL_BOUNCED for mail that was never offered to anyone.
		// It says nothing about the recipient, so it cannot suppress them.
		classification.Type = panmailv1.EmailEventType_EMAIL_EVENT_TYPE_REJECTED
		classification.RecipientAtFault = false
	}

	// Only recipients the message is not already finished with. A message-level
	// failure can now come on a later pass -- a partly delivered message's row
	// survives while a co-recipient is retried -- and recording this verdict
	// against everyone on the request gave a recipient who had been delivered
	// a REJECTED after its DELIVERED, and fired MAIL_REJECTED for mail that
	// arrived.
	recipients := w.unfinishedRecipients(bookCtx, e, uniqueRecipients(req.To, req.Cc, req.Bcc))
	retryPattern := w.getRetryPattern(bookCtx, e.TenantID)

	if delay, ok := nextRetryDelay(classification, e.RetryCount, retryPattern); ok {
		e.Status = entities.OutboxStatusDeferred
		e.NextRetryAt = time.Now().Add(delay)
		slog.Info("email delivery deferred for retry",
			"id", e.ID, "retry_count", e.RetryCount, "next_retry_at", e.NextRetryAt)

		w.recordForEach(bookCtx, e, req, recipients, panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DEFERRED)
		w.updateOutbox(bookCtx, e)
		return
	}

	e.Status = entities.OutboxStatusFailed
	slog.Info("email delivery failed permanently",
		"id", e.ID, "type", classification.Type.String(),
		"recipient_at_fault", classification.RecipientAtFault, "error", e.LastError)

	w.recordForEach(bookCtx, e, req, recipients, classification.Type)

	// Suppress only when the provider told us something about the address
	// itself. A connection, credential or policy failure applies to the send,
	// not to the people being written to, and suppressing them on that basis
	// silently destroys a tenant's ability to reach their own customers.
	//
	// RecipientAtFault holds for exactly two classifications, HARD_BOUNCE and
	// UNSUBSCRIBED, and the hard bounce is now suppressed centrally in
	// RecordEvent -- alongside the spam complaints that only ever arrive by
	// webhook. Narrowing to the unsubscribe leaves each address suppressed
	// once instead of twice; the recordForEach above has already handed the
	// bounce to the pipeline that acts on it.
	if classification.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_UNSUBSCRIBED {
		w.suppress(bookCtx, e, recipients, classification)
	}

	w.updateOutbox(bookCtx, e)
}

// nextRetryDelay reports the delay before the next attempt, and whether to
// retry at all.
func nextRetryDelay(c emailutil.Classification, retryCount int, pattern []string) (time.Duration, bool) {
	if !c.Retryable || retryCount > len(pattern) {
		return 0, false
	}

	d, err := time.ParseDuration(pattern[retryCount-1])
	if err != nil {
		// Fall back to a quadratic backoff rather than dropping the message
		// because an operator mistyped a duration.
		return time.Duration(retryCount*retryCount) * time.Minute, true
	}
	return d, true
}

func (w *queueWorker) recordForEach(
	ctx context.Context,
	e *entities.OutboxEmail,
	req *panmailv1.SendEmailRequest,
	recipients []string,
	eventType panmailv1.EmailEventType,
) {
	for _, recipient := range recipients {
		if err := w.emailUsecase.RecordEvent(ctx, e.TenantID, req.ProviderId, e.ID, eventType, recipient, req.Subject, e.LastError, nil); err != nil {
			slog.Error("failed to record delivery event", "error", err, "id", e.ID, "recipient", recipient)
		}
	}
}

func (w *queueWorker) suppress(ctx context.Context, e *entities.OutboxEmail, recipients []string, c emailutil.Classification) {
	reason := fmt.Sprintf("Automatic suppression due to %s: %s", c.Type.String(), e.LastError)

	for _, recipient := range recipients {
		if _, err := w.suppressionUsecase.Add(ctx, e.TenantID, &panmailv1.AddSuppressionRequest{
			Email:  recipient,
			Reason: reason,
		}); err != nil {
			slog.Error("failed to suppress recipient", "error", err, "recipient", recipient, "id", e.ID)
		}
	}
}

func (w *queueWorker) updateOutbox(ctx context.Context, e *entities.OutboxEmail) {
	bookkeep(ctx, "update outbox email status", e.ID, func(c context.Context) error {
		return w.outboxRepo.Update(c, e)
	})
}

func (w *queueWorker) deleteOutbox(ctx context.Context, id string) {
	bookkeep(ctx, "delete outbox email", id, func(c context.Context) error {
		return w.outboxRepo.Delete(c, id)
	})
}

// bookkeep runs the write that records what has already happened to a message.
//
// By the time this runs the send is over, so a failure here does not fail the
// message — it loses the record of it. The row keeps its old state, the lease
// expires, another worker claims it, and the recipient gets a second copy of an
// email that was already delivered.
//
// One attempt turned out not to be enough. Two gateways against one database
// exhausted the server's connections, every write in that window failed with
// "sorry, too many clients already", and the duplicates showed up at the far
// end. The connection bound in pkg/db is the fix for that particular cause;
// this is the fix for the shape of it, because any transient database error has
// the same consequence. A few short retries turn a hiccup into a non-event.
//
// It is still at-least-once — nothing here can make it exactly-once, since the
// send and the record of it are not one transaction — but the window shrinks
// from "one failed query" to "the database was unreachable for a second".
func bookkeep(ctx context.Context, what, id string, write func(context.Context) error) {
	// WithoutCancel, because a cancelled batch is exactly when this matters:
	// on shutdown the send has happened and the row still has to be settled.
	base := context.WithoutCancel(ctx)

	var err error
	for attempt := range bookkeepingAttempts {
		if attempt > 0 {
			time.Sleep(bookkeepingBackoff << (attempt - 1))
		}

		attemptCtx, cancel := context.WithTimeout(base, bookkeepingTimeout)
		err = write(attemptCtx)
		cancel()

		if err == nil {
			if attempt > 0 {
				slog.Warn("outbox bookkeeping succeeded on retry",
					"operation", what, "id", id, "attempts", attempt+1)
			}
			return
		}
	}

	// Naming the consequence, because "failed to delete outbox email" reads as
	// a stale row and the real cost is a second copy in someone's inbox.
	slog.Error("failed to "+what+"; the message may be sent again when the lease expires",
		"error", err, "id", id, "attempts", bookkeepingAttempts)
}

// SetRetryPatternSource installs the source of the deployment-wide schedule.
// Called during wiring, before the worker starts.
func (w *queueWorker) SetRetryPatternSource(src RetryPatternSource) {
	w.retryPatternSource = src
}

// globalPattern is the schedule for a tenant that has not set its own. An
// unset or empty source means the compiled default rather than no retries at
// all — a deployment that never opened the settings page still retries.
func (w *queueWorker) globalPattern() []string {
	if w.retryPatternSource != nil {
		if pattern := w.retryPatternSource.RetryPattern(); len(pattern) > 0 {
			return pattern
		}
	}
	return defaultRetryPattern
}

func (w *queueWorker) getRetryPattern(ctx context.Context, tenantID string) []string {
	if pattern, ok := w.retryPatterns.Get(tenantID); ok {
		return pattern
	}

	pattern := w.globalPattern()
	if tenant, err := w.tenantUsecase.GetTenantByID(ctx, tenantID); err == nil && tenant != nil && len(tenant.RetryPattern) > 0 {
		pattern = tenant.RetryPattern
	}

	w.retryPatterns.Put(tenantID, pattern)
	return pattern
}

// How often the terminal-row sweep runs, at most.
const prunePeriod = time.Hour

// pruneIfDue removes failed messages older than the configured retention, and
// idempotency keys past their window.
//
// Runs on the worker rather than as its own goroutine so it cannot overlap a
// send batch, and only when the queue is already drained: housekeeping must
// never be the reason mail is late.
func (w *queueWorker) pruneIfDue(ctx context.Context) {
	if !w.lastPrune.IsZero() && time.Since(w.lastPrune) < prunePeriod {
		return
	}
	w.lastPrune = time.Now()

	pruneCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	defer cancel()

	// Whatever the failed-message retention says, including off: a key's
	// lifetime is part of the API's contract, not an operator's policy, and an
	// expired one already answers nothing.
	keyCutoff := time.Now().Add(-IdempotencyKeyWindow)
	if removed, err := w.outboxRepo.PruneIdempotencyKeys(pruneCtx, keyCutoff); err != nil {
		slog.Warn("failed to prune expired idempotency keys", "error", err, "cutoff", keyCutoff)
	} else if removed > 0 {
		slog.Info("pruned expired idempotency keys", "removed", removed, "older_than", keyCutoff)
	}

	retention := time.Duration(w.retention.Load())
	if retention <= 0 {
		return
	}
	cutoff := time.Now().Add(-retention)
	removed, err := w.outboxRepo.PruneTerminal(pruneCtx, cutoff)
	if err != nil {
		// Housekeeping failing is not a reason to stop sending; it will be
		// retried on the next period.
		slog.Warn("failed to prune terminal outbox rows", "error", err, "cutoff", cutoff)
		return
	}
	if removed > 0 {
		slog.Info("pruned terminal outbox rows", "removed", removed, "older_than", cutoff)
	}
}

// SetRetention configures how long a permanently failed message is kept. Safe
// to call while the worker is running.
func (w *queueWorker) SetRetention(d time.Duration) { w.retention.Store(int64(d)) }

// reschedulePaced puts a paced message back for its slot.
//
// DEFERRED rather than PENDING so the claim query holds it until next_retry_at,
// and created_at is untouched so it keeps its place in line when it returns.
// LastError is left alone: it records the last thing that went wrong, and
// being paced is not that.
func (w *queueWorker) reschedulePaced(ctx context.Context, e *entities.OutboxEmail, after time.Duration) {
	now := time.Now()
	e.Status = entities.OutboxStatusDeferred
	e.NextRetryAt = now.Add(after)
	e.UpdatedAt = now

	slog.Debug("email delivery paced", "id", e.ID, "next_attempt_at", e.NextRetryAt)
	w.updateOutbox(ctx, e)
}

// handleRecipientFailures settles a delivery pass from each failed recipient's
// own verdict.
//
// The send path has already recorded DELIVERED for the recipients that got the
// message and DEFERRED for each failed attempt. What is left is the final word
// for recipients that are finished, and whether the row stays for the rest.
// Nothing here is recorded against a recipient that was delivered.
func (w *queueWorker) handleRecipientFailures(
	ctx context.Context, e *entities.OutboxEmail, req *panmailv1.SendEmailRequest, rf *RecipientFailuresError,
) {
	e.UpdatedAt = time.Now()
	e.LastError = rf.Error()

	for _, f := range rf.Permanent() {
		w.recordRecipientFailure(ctx, e, req, f)
		// A hard bounce or a complaint suppresses itself through RecordEvent.
		// An unsubscribe carried in an SMTP reply does not -- RecordEvent leaves
		// UNSUBSCRIBED to the unsubscribe handler -- so it is suppressed here, as
		// the message-level path did, but for this recipient alone.
		if f.Class.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_UNSUBSCRIBED {
			if _, err := w.suppressionUsecase.Add(ctx, e.TenantID, &panmailv1.AddSuppressionRequest{
				Email:  f.Recipient,
				Reason: fmt.Sprintf("Automatic suppression due to %s: %v", f.Class.Type.String(), f.Err),
			}); err != nil {
				slog.Error("failed to suppress recipient", "error", err, "recipient", f.Recipient, "id", e.ID)
			}
		}
	}

	retry := rf.Retryable()
	if len(retry) == 0 {
		// Everyone is finished. If this pass delivered to anyone the message did
		// what it could, which is how a partial success has always ended; if it
		// delivered to no one, it failed.
		if rf.Delivered > 0 {
			w.deleteOutbox(ctx, e.ID)
			return
		}
		e.Status = entities.OutboxStatusFailed
		w.updateOutbox(ctx, e)
		return
	}

	// Some recipients are worth another attempt, so the row stays. The next
	// pass skips everyone delivered or settled, so it goes to them alone.
	//
	// A pass that delivered to anyone made progress, and is not spent from
	// the retry schedule. Counting it bounded how many recipients a message
	// could ever reach by the length of the schedule rather than by whether
	// they could be delivered to. It cannot loop: every such pass leaves fewer
	// recipients to go, and a pass that delivers no one is counted.
	if rf.Delivered == 0 {
		e.RetryCount++
	}
	attempt := max(e.RetryCount, 1)
	if delay, ok := nextRetryDelay(retry[0].Class, attempt, w.getRetryPattern(ctx, e.TenantID)); ok {
		e.Status = entities.OutboxStatusDeferred
		e.NextRetryAt = time.Now().Add(delay)
		w.updateOutbox(ctx, e)
		return
	}

	// Out of attempts: the recipients still failing get their final verdict,
	// and only they.
	for _, f := range retry {
		w.recordRecipientFailure(ctx, e, req, f)
	}
	e.Status = entities.OutboxStatusFailed
	w.updateOutbox(ctx, e)
}

// recordRecipientFailure records one recipient's verdict with that recipient's
// own error, so a suppression reason or a webhook payload never carries a
// co-recipient's diagnostic.
func (w *queueWorker) recordRecipientFailure(
	ctx context.Context, e *entities.OutboxEmail, req *panmailv1.SendEmailRequest, f RecipientFailure,
) {
	if err := w.emailUsecase.RecordEvent(ctx, e.TenantID, req.ProviderId, e.ID,
		f.Class.Type, f.Recipient, req.Subject, f.Err.Error(), nil); err != nil {
		slog.Error("failed to record recipient outcome", "error", err, "id", e.ID, "recipient", f.Recipient)
	}
}

// finishedRecipientLister is implemented by the send usecase. It is optional
// here only so test doubles need not implement it; production wiring must, and
// the assertion below makes that a compile error rather than a silent return to
// recording verdicts against delivered recipients.
type finishedRecipientLister interface {
	FinishedRecipients(ctx context.Context, tenantID, messageID string) (map[string]bool, error)
}

var _ finishedRecipientLister = (*sendEmailUsecase)(nil)

// unfinishedRecipients drops the recipients a message is already done with.
//
// If the history cannot be read, every recipient is kept: a verdict recorded
// twice for a delivered recipient is a wrong event, but a verdict lost for an
// undelivered one is a failure nobody hears about, which is worse.
func (w *queueWorker) unfinishedRecipients(ctx context.Context, e *entities.OutboxEmail, recipients []string) []string {
	lister, ok := w.emailUsecase.(finishedRecipientLister)
	if !ok {
		return recipients
	}
	finished, err := lister.FinishedRecipients(ctx, e.TenantID, e.ID)
	if err != nil {
		slog.Error("failed to read which recipients are finished; recording for all", "error", err, "id", e.ID)
		return recipients
	}
	if len(finished) == 0 {
		return recipients
	}
	out := recipients[:0:0]
	for _, r := range recipients {
		if !finished[r] {
			out = append(out, r)
		}
	}
	return out
}
