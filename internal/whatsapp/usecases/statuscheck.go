package usecases

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

// Qontak tells Panmail what became of a send only through its webhook. A
// webhook that never comes (Qontak pointed elsewhere, the gateway out of
// reach, an event Qontak dropped) would leave a send at Accepted for good,
// with no WhatsApp status and no reason, even when WhatsApp refused it. So
// the worker also reads Qontak's broadcast log for sends whose end it has
// not heard.
const (
	// statusCheckEvery is how often the worker looks for such sends.
	statusCheckEvery = time.Minute
	// statusCheckAfter gives the webhook time to come first.
	statusCheckAfter = time.Minute
	// statusCheckWindow is how long a send is checked for. WhatsApp keeps
	// trying an offline phone for about a day.
	statusCheckWindow = 26 * time.Hour
	// statusCheckMaxWait bounds the wait between checks of one send; the
	// wait grows with the send's age, from statusCheckEvery.
	statusCheckMaxWait = 30 * time.Minute
	// statusCheckBatch is how many sends one pass reads, and
	// statusCheckCalls how many broadcast logs it asks Qontak for.
	statusCheckBatch = 500
	statusCheckCalls = 20
	// logPage and logPages bound the reading of one broadcast's log.
	logPage  = 100
	logPages = 50
	// logBytes bounds one page of the log kept to show entries as sent.
	logBytes = 1 << 20
)

// statusChecks is the worker's memory of when each send is next checked.
// Only the status-check loop touches it.
type statusChecks struct {
	cursorAt time.Time
	cursorID string
	next     map[string]statusCheck
}

type statusCheck struct {
	at      time.Time
	created time.Time
}

// runStatusChecks checks statuses until ctx ends.
func (w *Worker) runStatusChecks(ctx context.Context) {
	ticker := time.NewTicker(statusCheckEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		w.CheckStatuses(ctx)
	}
}

// CheckStatuses reads Qontak's broadcast log for accepted sends not yet
// known to be delivered, read or failed, and records what it says. It returns how many
// sends got a new status.
func (w *Worker) CheckStatuses(ctx context.Context) int {
	c := &w.checks
	now := w.now()
	if c.next == nil {
		c.next = map[string]statusCheck{}
	}
	for id, s := range c.next {
		if now.Sub(s.created) > statusCheckWindow {
			delete(c.next, id)
		}
	}
	ds, err := w.repo.AwaitingStatus(ctx, now.Add(-statusCheckWindow), now.Add(-statusCheckAfter), c.cursorAt, c.cursorID, statusCheckBatch)
	if err != nil {
		slog.Error("whatsapp: failed to list sends awaiting a status", "error", err)
		return 0
	}
	if len(ds) < statusCheckBatch {
		c.cursorAt, c.cursorID = time.Time{}, ""
	} else {
		last := ds[len(ds)-1]
		c.cursorAt, c.cursorID = last.CreatedAt, last.ID
	}

	type key struct{ provider, broadcast string }
	var order []key
	groups := map[key][]*entities.Delivery{}
	for _, d := range ds {
		if s, ok := c.next[d.ID]; ok && now.Before(s.at) {
			continue
		}
		k := key{d.ProviderID, d.BroadcastID}
		if _, ok := groups[k]; !ok {
			if len(order) == statusCheckCalls {
				continue
			}
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}

	changed := 0
	for _, k := range order {
		group := groups[k]
		for _, d := range group {
			c.next[d.ID] = statusCheck{at: now.Add(checkWait(now.Sub(d.CreatedAt))), created: d.CreatedAt}
		}
		p, err := w.provider(ctx, k.provider)
		if err != nil {
			slog.Warn("whatsapp: failed to read a provider for a status check", "provider_id", k.provider, "error", err)
			continue
		}
		if p == nil || p.Kind.Or0() != entities.KindQontak {
			// Deleted, or an API whose statuses only come by webhook.
			for _, d := range group {
				c.next[d.ID] = statusCheck{at: d.CreatedAt.Add(statusCheckWindow), created: d.CreatedAt}
			}
			continue
		}
		if p.Health == entities.HealthUnhealthy {
			continue
		}
		log, err := w.broadcastLog(ctx, p, k.broadcast)
		if err != nil {
			slog.Warn("whatsapp: failed to read a Qontak broadcast log", "provider_id", p.ID, "broadcast_id", k.broadcast, "error", err)
			continue
		}
		for _, d := range group {
			e, ok := log[d.ToNumber]
			if !ok {
				continue
			}
			// Kept whatever it says: a send that stays at Accepted is when
			// someone looks.
			keepResult(ctx, w.responses, p, d, "broadcast log", string(e.raw), now)
			st := entities.ParseStatus(e.Status)
			if st == entities.StatusNone {
				continue
			}
			errText := channels.FailureReason(0, given(e.WhatsAppErrorMessage))
			if st == entities.StatusFailed && errText == "" {
				errText = "WhatsApp did not deliver the message; Qontak's broadcast log gives no reason"
			}
			_, ch, err := applyStatus(ctx, w.repo, w.events, repositories.StatusUpdate{
				TenantID: d.TenantID, BroadcastID: d.BroadcastID, ToNumber: d.ToNumber,
				Status: st, WaMessageID: given(e.WhatsAppMessageID), ErrorText: clip(errText), At: now.UTC(),
			})
			if err != nil {
				slog.Warn("whatsapp: failed to record a status from Qontak's broadcast log", "delivery_id", d.ID, "error", err)
				continue
			}
			if ch {
				changed++
			}
		}
	}
	return changed
}

// checkWait is how long to wait before checking a send of this age again.
func checkWait(age time.Duration) time.Duration {
	return min(max(age/2, statusCheckEvery), statusCheckMaxWait)
}

// broadcastLog reads a broadcast's log, keyed by the recipient's digits.
func (w *Worker) broadcastLog(ctx context.Context, p *entities.Provider, id string) (map[string]logEntry, error) {
	c, err := w.gateway.Client(p)
	if err != nil {
		return nil, err
	}
	out := map[string]logEntry{}
	// Qontak's offset is a page number, from 1.
	for page := range logPages {
		cctx, cancel := withTimeout(ctx)
		got := responses.Captured{Limit: logBytes}
		pg, err := c.BroadcastLog(responses.WithCapture(cctx, &got), id, qontak.ListParams{Offset: page + 1, Limit: logPage})
		cancel()
		if err != nil {
			return nil, err
		}
		raw := rawEntries(got.Body, len(pg.Items))
		for i, e := range pg.Items {
			if n := Digits(e.ContactPhoneNumber); n != "" {
				out[n] = logEntry{BroadcastLogEntry: e, raw: raw[i]}
			}
		}
		if len(pg.Items) < logPage {
			break
		}
	}
	return out, nil
}

// logEntry is one recipient's entry in a broadcast's log, with its JSON.
type logEntry struct {
	qontak.BroadcastLogEntry
	raw json.RawMessage
}

// rawEntries are the n entries of a log page as Qontak wrote them, empty when
// the page was too long to keep whole.
func rawEntries(page string, n int) []json.RawMessage {
	var v struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(page), &v) != nil || len(v.Data) != n {
		return make([]json.RawMessage, n)
	}
	return v.Data
}

// keepResult keeps what the provider said became of a delivery.
func keepResult(ctx context.Context, s responses.Saver, p *entities.Provider, d *entities.Delivery, via, body string, at time.Time) {
	if s == nil || body == "" {
		return
	}
	s.Save(ctx, responses.Response{
		TenantID: d.TenantID, MessageID: d.MessageID, Subject: d.ID,
		Kind: responses.KindDelivery, Channel: responses.ChannelWhatsApp, Source: p.Kind.Label(), Via: via,
		Body: body, At: at.UTC(),
	})
}

// given drops the "n/a" Qontak writes where it has no value.
func given(s string) string {
	if s == "n/a" {
		return ""
	}
	return s
}

// applyStatus records a status for one recipient of a broadcast and raises
// the tenant's WHATSAPP_STATUS webhook when it changed anything. It returns
// nil when no send matches.
func applyStatus(ctx context.Context, repo repositories.Repository, ev *events, u repositories.StatusUpdate) (*entities.Delivery, bool, error) {
	d, changed, err := repo.ApplyStatus(ctx, u)
	if err != nil || d == nil || !changed {
		// Nothing new (a retried webhook): the tenant heard about it already.
		return d, changed, err
	}
	trig := panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS
	if !ev.wants(ctx, u.TenantID, trig) {
		return d, true, nil
	}
	msg, err := repo.GetMessage(ctx, u.TenantID, d.MessageID)
	if err != nil {
		return d, true, err
	}
	ev.emit(ctx, u.TenantID, trig, deliveryEvent(d, msg))
	return d, true, nil
}
