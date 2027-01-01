package usecases

import (
	"cmp"
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/event"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

// maxReplyText is WhatsApp's limit on a text message.
const maxReplyText = 4096

var replyTypes = []string{qontak.MessageText, qontak.MessageImage, qontak.MessageDocument, qontak.MessageAudio, qontak.MessageVideo}

// Inbox takes the providers' webhooks, keeps conversations and sends
// replies.
type Inbox struct {
	repo    repositories.Repository
	gateway *Gateway
	events  *events
	now     func() time.Time
	newID   func() string
	// publicURL is this gateway's public base URL: Twilio signs the URL it
	// called, so it is needed to check a signature. Nil reads as "".
	publicURL func() string
	// responses keeps what a provider says became of a send; nil keeps
	// nothing.
	responses responses.Saver
}

// SetResponses gives the inbox where to keep what a provider says became of
// a send.
func (u *Inbox) SetResponses(s responses.Saver) { u.responses = s }

// SetPublicURL gives the inbox the gateway's public base URL.
func (u *Inbox) SetPublicURL(f func() string) { u.publicURL = f }

// NewInbox builds the usecase. notifier and subscribed may be nil.
func NewInbox(repo repositories.Repository, gateway *Gateway, notifier Notifier, subscribed SubscribedFunc) *Inbox {
	return &Inbox{
		repo: repo, gateway: gateway, events: newEvents(notifier, subscribed),
		now: time.Now, newID: func() string { return uuid.New().String() },
	}
}

// --- webhooks ---------------------------------------------------------------

// WebhookCall is one HTTP call to a provider's webhook URL.
type WebhookCall struct {
	Method string
	// RequestURI is the path and query as called, for Twilio's signature.
	RequestURI string
	Header     http.Header
	Query      url.Values
	Body       []byte
}

// HandleWebhook takes one call to providerID's webhook URL, and answers
// what the response body should be: Meta's challenge on its GET handshake,
// otherwise "". It answers ErrWebhookRefused when the provider, the secret
// or the signature is wrong, and nil for anything it reads, including
// events it has no use for: the APIs retry a call that fails, and an event
// Panmail ignores will not change.
func (u *Inbox) HandleWebhook(ctx context.Context, providerID, secret string, call WebhookCall) (string, error) {
	p, err := u.repo.ProviderByID(ctx, providerID)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", ErrWebhookRefused
	}
	switch p.Kind.Or0() {
	case entities.KindMeta:
		return u.metaWebhook(ctx, p, secret, call)
	case entities.KindTwilio:
		return "", u.twilioWebhook(ctx, p, call)
	}
	if call.Method != http.MethodPost || !secretMatches(p, secret) {
		return "", ErrWebhookRefused
	}
	return "", u.qontakWebhook(ctx, p, call.Body)
}

func secretMatches(p *entities.Provider, secret string) bool {
	return p.WebhookSecretHash != "" &&
		subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(p.WebhookSecretHash)) == 1
}

func (u *Inbox) qontakWebhook(ctx context.Context, p *entities.Provider, body []byte) error {
	ev, err := event.Parse(body)
	if err != nil {
		slog.Warn("whatsapp: unreadable webhook", "provider_id", p.ID, "error", err)
		return nil
	}
	switch ev.Kind {
	case event.KindCustomerMessage, event.KindAgentMessage:
		return u.message(ctx, p, ev)
	case event.KindMessageStatus:
		if m := ev.Message; m != nil {
			if _, err := u.repo.ApplyChatStatus(ctx, p.TenantID, m.ID, entities.ParseStatus(m.Status), "", u.now().UTC()); err != nil {
				return err
			}
		}
	case event.KindBroadcastStatus:
		return u.broadcastStatus(ctx, p, ev.Broadcast, body)
	case event.KindTemplateStatus:
		return u.templateStatus(ctx, p, ev.Template)
	}
	return nil
}

// metaWebhook takes Meta's GET handshake, which proves the URL by echoing
// a challenge when the verify token is the URL's secret, and its signed
// POSTs.
func (u *Inbox) metaWebhook(ctx context.Context, p *entities.Provider, secret string, call WebhookCall) (string, error) {
	if !secretMatches(p, secret) {
		return "", ErrWebhookRefused
	}
	switch call.Method {
	case http.MethodGet:
		q := call.Query
		if q.Get("hub.mode") != "subscribe" || !secretMatches(p, q.Get("hub.verify_token")) {
			return "", ErrWebhookRefused
		}
		return q.Get("hub.challenge"), nil
	case http.MethodPost:
	default:
		return "", ErrWebhookRefused
	}
	if !channels.VerifyMeta(p.SigningSecret, call.Header.Get("X-Hub-Signature-256"), call.Body) {
		return "", ErrWebhookRefused
	}
	in, err := channels.ParseMeta(call.Body)
	if err != nil {
		slog.Warn("whatsapp: unreadable Meta webhook", "provider_id", p.ID, "error", err)
		return "", nil
	}
	return "", u.inbound(ctx, p, in)
}

// twilioWebhook takes Twilio's form POSTs, signed with the account's auth
// token over the URL it called. The URL's last segment is not checked: the
// signature is the proof, and status callbacks carry no secret.
func (u *Inbox) twilioWebhook(ctx context.Context, p *entities.Provider, call WebhookCall) error {
	if call.Method != http.MethodPost {
		return ErrWebhookRefused
	}
	form, err := url.ParseQuery(string(call.Body))
	if err != nil {
		return ErrWebhookRefused
	}
	sig := call.Header.Get("X-Twilio-Signature")
	ok := false
	for _, base := range u.publicBases(p) {
		if channels.VerifyTwilio(p.ClientSecret, base+call.RequestURI, form, sig) {
			ok = true
			break
		}
	}
	if !ok {
		return ErrWebhookRefused
	}
	if form.Get("AccountSid") != "" && form.Get("AccountSid") != p.ClientID {
		return ErrWebhookRefused
	}
	return u.inbound(ctx, p, channels.ParseTwilio(form, u.now()))
}

// publicBases are the base URLs a webhook may have been given under: the
// gateway's public URL now, and the one it had when the webhook was set.
func (u *Inbox) publicBases(p *entities.Provider) []string {
	var out []string
	if u.publicURL != nil {
		if b := strings.TrimRight(strings.TrimSpace(u.publicURL()), "/"); b != "" {
			out = append(out, b)
		}
	}
	if b := strings.TrimRight(p.WebhookBaseURL, "/"); b != "" && !slices.Contains(out, b) {
		out = append(out, b)
	}
	return out
}

// inbound records what a Meta or Twilio webhook said.
func (u *Inbox) inbound(ctx context.Context, p *entities.Provider, in channels.Inbound) error {
	for _, m := range in.Messages {
		if err := u.directMessage(ctx, p, m); err != nil {
			return err
		}
	}
	for _, s := range in.Statuses {
		if err := u.directStatus(ctx, p, s); err != nil {
			return err
		}
	}
	for _, t := range in.Templates {
		if err := u.directTemplate(ctx, p, t); err != nil {
			return err
		}
	}
	return nil
}

// routeSender picks the provider of the same account that sends from
// senderID: Meta calls one URL per app for all its numbers.
func (u *Inbox) routeSender(ctx context.Context, p *entities.Provider, senderID string) (*entities.Provider, error) {
	if senderID == "" || senderID == p.ChannelIntegrationID {
		return p, nil
	}
	all, err := u.repo.ListProviders(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		if o.Kind.Or0() == p.Kind.Or0() && o.ChannelIntegrationID == senderID && o.ClientID == p.ClientID {
			return o, nil
		}
	}
	return nil, nil
}

// directRoom is the conversation key of a customer and a number on Meta or
// Twilio, which have no rooms of their own.
func directRoom(p *entities.Provider, customer string) string {
	return strings.ToLower(p.Kind.Label()) + ":" + p.ChannelIntegrationID + ":" + customer
}

func (u *Inbox) directMessage(ctx context.Context, p *entities.Provider, m channels.InMessage) error {
	if m.ID == "" || m.From == "" {
		return nil
	}
	p, err := u.routeSender(ctx, p, m.SenderID)
	if err != nil || p == nil {
		return err
	}
	now := u.now().UTC()
	at := m.At
	if at.IsZero() || at.After(now.Add(time.Minute)) {
		at = now
	}
	typ := m.Type
	if !slices.Contains(replyTypes, typ) {
		typ = qontak.MessageText
		if m.Text == "" {
			m.Text = "[" + m.Type + "]"
		}
	}
	cm := &entities.ChatMessage{
		ID: u.newID(), TenantID: p.TenantID, QontakID: m.ID, Direction: entities.DirectionInbound,
		SenderName: clip(m.Name), Type: typ, Text: m.Text, MediaURL: m.MediaURL,
		Status: entities.StatusDelivered, CreatedAt: at, UpdatedAt: at,
	}
	room := directRoom(p, m.From)
	conv, added, err := u.repo.RecordMessage(ctx, repositories.InboundMessage{
		TenantID: p.TenantID, ProviderID: p.ID, ConversationID: u.newID(), RoomID: room,
		CustomerNumber: m.From, CustomerName: clip(m.Name), Cloud: p.Kind.Or0() == entities.KindMeta,
		Message: cm,
	})
	if err != nil || !added {
		return err
	}
	u.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_MESSAGE_RECEIVED, InboundEvent{
		ProviderID: p.ID, ConversationID: conv.ID, MessageID: cm.ID, RoomID: room,
		From: conv.CustomerNumber, Name: conv.CustomerName, Type: cm.Type, Text: cm.Text, MediaURL: cm.MediaURL,
		ReplyBefore: conv.WindowClosesAt().Unix(), ReceivedAt: at.Unix(),
	})
	return nil
}

// directStatus applies a status to the delivery or the reply it names:
// Panmail keeps the API's message id as a delivery's broadcast id and a
// reply's Qontak id.
func (u *Inbox) directStatus(ctx context.Context, p *entities.Provider, s channels.StatusUpdate) error {
	st := entities.ParseStatus(s.Status)
	if st == entities.StatusNone || s.ID == "" {
		return nil
	}
	now := u.now().UTC()
	d, changed, err := u.repo.ApplyStatus(ctx, repositories.StatusUpdate{
		TenantID: p.TenantID, BroadcastID: s.ID, ToNumber: s.Recipient,
		Status: st, WaMessageID: s.ID, ErrorText: clip(s.Error), At: now,
	})
	if err != nil {
		return err
	}
	if d == nil {
		_, err := u.repo.ApplyChatStatus(ctx, p.TenantID, s.ID, st, clip(s.Error), now)
		return err
	}
	if !changed {
		// A status already applied: the provider retried its webhook, or
		// sent statuses out of order. The tenant heard about it already.
		return nil
	}
	keepResult(ctx, u.responses, p, d, "webhook", s.Raw, now)
	ev := panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS
	if !u.events.wants(ctx, p.TenantID, ev) {
		return nil
	}
	msg, err := u.repo.GetMessage(ctx, p.TenantID, d.MessageID)
	if err != nil {
		return err
	}
	u.events.emit(ctx, p.TenantID, ev, deliveryEvent(d, msg))
	return nil
}

// directTemplate takes a template's review verdict to every provider of
// the account: templates belong to the account, not the number.
func (u *Inbox) directTemplate(ctx context.Context, p *entities.Provider, t channels.TemplateUpdate) error {
	if t.ID == "" || t.Status == "" {
		return nil
	}
	all, err := u.repo.ListProviders(ctx, p.TenantID)
	if err != nil {
		return err
	}
	now := u.now().UTC()
	for _, o := range all {
		if o.Kind.Or0() != p.Kind.Or0() || o.ClientID != p.ClientID {
			continue
		}
		cur, err := u.repo.GetTemplate(ctx, p.TenantID, o.ID, t.ID)
		if err != nil {
			return err
		}
		nt := cur
		if nt == nil {
			// Not synced yet: keep what the webhook says until a sync
			// brings the body.
			nt = &entities.Template{
				ProviderID: o.ID, ID: t.ID, TenantID: p.TenantID, Name: t.Name, Language: t.Language,
			}
		}
		nt.Status, nt.UpdatedAt = t.Status, now
		if err := u.repo.UpsertTemplate(ctx, nt); err != nil {
			return err
		}
		u.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_TEMPLATE_STATUS, TemplateEvent{
			ProviderID: o.ID, TemplateID: nt.ID, Name: nt.Name, Language: nt.Language, Category: nt.Category, Status: nt.Status,
		})
	}
	return nil
}

// route picks the provider an event of integration belongs to. Qontak keeps
// one webhook URL per organization, so the URL's provider can receive
// events for the organization's other numbers; those go to the tenant's
// provider for that number, or nowhere.
func (u *Inbox) route(ctx context.Context, p *entities.Provider, integrationID string) (*entities.Provider, error) {
	if integrationID == "" || integrationID == p.ChannelIntegrationID {
		return p, nil
	}
	all, err := u.repo.ListProviders(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		if o.ChannelIntegrationID == integrationID && o.ClientID == p.ClientID {
			return o, nil
		}
	}
	return nil, nil
}

func (u *Inbox) message(ctx context.Context, p *entities.Provider, ev event.Event) error {
	m := ev.Message
	if m == nil || m.ID == "" || m.RoomID == "" {
		return nil
	}
	p, err := u.route(ctx, p, cmp.Or(m.Channel.ID, m.Room.ChannelIntegrationID))
	if err != nil || p == nil {
		return err
	}
	now := u.now().UTC()
	at := m.CreatedAt.UTC()
	if at.IsZero() || at.After(now.Add(time.Minute)) {
		at = now
	}
	dir := entities.DirectionOutbound
	if ev.Kind == event.KindCustomerMessage {
		dir = entities.DirectionInbound
	}
	cm := &entities.ChatMessage{
		ID: u.newID(), TenantID: p.TenantID, QontakID: m.ID, Direction: dir,
		SenderName: clip(m.Sender.Name), Type: cmp.Or(m.Type, qontak.MessageText),
		Text: m.Text, MediaURL: m.MediaURL(), Status: entities.ParseStatus(m.Status),
		CreatedAt: at, UpdatedAt: at,
	}
	conv, added, err := u.repo.RecordMessage(ctx, repositories.InboundMessage{
		TenantID: p.TenantID, ProviderID: p.ID, ConversationID: u.newID(), RoomID: m.RoomID,
		CustomerNumber: Digits(m.Room.AccountUniqID), CustomerName: clip(m.Room.Name),
		Cloud:   m.Room.Cloud() || m.Channel.TargetChannel == qontak.ChannelWhatsAppCloud || p.Cloud,
		Message: cm,
	})
	if err != nil || !added || dir != entities.DirectionInbound {
		return err
	}
	u.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_MESSAGE_RECEIVED, InboundEvent{
		ProviderID: p.ID, ConversationID: conv.ID, MessageID: cm.ID, RoomID: m.RoomID,
		From: conv.CustomerNumber, Name: conv.CustomerName, Type: cm.Type, Text: cm.Text, MediaURL: cm.MediaURL,
		ReplyBefore: conv.WindowClosesAt().Unix(), ReceivedAt: at.Unix(),
	})
	return nil
}

// qontakFailure words a failed Qontak status, with WhatsApp's own error code
// when Qontak relays it.
func qontakFailure(b *event.BroadcastStatus) string {
	text := b.ErrorText()
	for _, e := range b.Errors() {
		if e.Code != 0 {
			return channels.FailureReason(e.Code, text)
		}
	}
	return channels.FailureReason(0, text)
}

func (u *Inbox) broadcastStatus(ctx context.Context, p *entities.Provider, b *event.BroadcastStatus, body []byte) error {
	if b == nil || b.MessagesBroadcastID == "" {
		return nil
	}
	st := entities.ParseStatus(b.Status)
	if st == entities.StatusNone {
		return nil
	}
	d, changed, err := applyStatus(ctx, u.repo, u.events, repositories.StatusUpdate{
		TenantID: p.TenantID, BroadcastID: b.MessagesBroadcastID, ToNumber: Digits(b.ContactPhoneNumber),
		Status: st, WaMessageID: given(b.WhatsAppMessageID), ErrorText: clip(qontakFailure(b)), At: u.now().UTC(),
	})
	if d != nil && changed {
		keepResult(ctx, u.responses, p, d, "webhook", string(body), u.now())
	}
	if err == nil && d == nil {
		// Said so, so that a status that never shows up can be traced: a
		// send from another system, or one Panmail no longer keeps.
		slog.Warn("whatsapp: a Qontak broadcast status matched no send",
			"provider_id", p.ID, "broadcast_id", b.MessagesBroadcastID, "status", b.Status)
	}
	return err
}

func (u *Inbox) templateStatus(ctx context.Context, p *entities.Provider, t *qontak.Template) error {
	if t == nil || t.ID == "" {
		return nil
	}
	// Templates belong to the organization: every provider of it gets the
	// news.
	all, err := u.repo.ListProviders(ctx, p.TenantID)
	if err != nil {
		return err
	}
	now := u.now().UTC()
	for _, o := range all {
		if o.ClientID != p.ClientID {
			continue
		}
		cur, err := u.repo.GetTemplate(ctx, p.TenantID, o.ID, t.ID)
		if err != nil {
			return err
		}
		nt := TemplateFrom(*t, p.TenantID, o.ID, now)
		if cur != nil && nt.Body == "" {
			// A status-only payload: keep what was copied before.
			cur.Status, cur.UpdatedAt = nt.Status, now
			nt = cur
		}
		if err := u.repo.UpsertTemplate(ctx, nt); err != nil {
			return err
		}
		u.events.emit(ctx, p.TenantID, panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_TEMPLATE_STATUS, TemplateEvent{
			ProviderID: o.ID, TemplateID: nt.ID, Name: nt.Name, Language: nt.Language, Category: nt.Category, Status: nt.Status,
		})
	}
	return nil
}

// --- conversations ----------------------------------------------------------

// Conversations lists conversations, most recent first.
func (u *Inbox) Conversations(ctx context.Context, tenantID, providerID, query string, size int, before time.Time) ([]*entities.Conversation, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if len(query) > 100 {
		return nil, invalid("query must be at most 100 bytes")
	}
	return u.repo.ListConversations(ctx, tenantID, providerID, query, n, before)
}

// Messages returns a conversation and its messages, newest first.
func (u *Inbox) Messages(ctx context.Context, tenantID, conversationID string, size int, before time.Time) (*entities.Conversation, []*entities.ChatMessage, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, nil, err
	}
	c, err := u.conversation(ctx, tenantID, conversationID)
	if err != nil {
		return nil, nil, err
	}
	ms, err := u.repo.ListChatMessages(ctx, tenantID, conversationID, n, before)
	return c, ms, err
}

func (u *Inbox) conversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error) {
	c, err := u.repo.GetConversation(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrConversationNotFound
	}
	return c, nil
}

// MarkRead clears a conversation's unread count, in Panmail and, for a
// Qontak provider, in Qontak.
func (u *Inbox) MarkRead(ctx context.Context, tenantID, id string) error {
	c, err := u.conversation(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if err := u.repo.MarkConversationRead(ctx, tenantID, id); err != nil {
		return err
	}
	// Qontak's own count is a courtesy to its agents: a failure is logged.
	if p, err := u.repo.GetProvider(ctx, tenantID, c.ProviderID, true); err == nil && p != nil {
		if cl, err := u.gateway.Client(p); err == nil && cl != nil {
			cctx, cancel := withTimeout(ctx)
			defer cancel()
			if err := cl.MarkRoomRead(cctx, c.RoomID); err != nil {
				slog.Warn("whatsapp: Qontak did not mark the room read", "room_id", c.RoomID, "error", err)
			}
		}
	}
	return nil
}

// Reply is a free message into a conversation.
type Reply struct {
	Type     string
	Text     string
	MediaURL string
}

func (r *Reply) check() error {
	r.Type = cmp.Or(strings.ToLower(strings.TrimSpace(r.Type)), qontak.MessageText)
	r.MediaURL = strings.TrimSpace(r.MediaURL)
	if !slices.Contains(replyTypes, r.Type) {
		return invalid("type must be one of %s", strings.Join(replyTypes, ", "))
	}
	if utf8.RuneCountInString(r.Text) > maxReplyText || !utf8.ValidString(r.Text) {
		return invalid("text must be at most %d characters", maxReplyText)
	}
	if r.Type == qontak.MessageText {
		if strings.TrimSpace(r.Text) == "" {
			return invalid("text is required")
		}
		if r.MediaURL != "" {
			return invalid("a text message takes no media_url")
		}
		return nil
	}
	u, err := url.Parse(r.MediaURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return invalid("media_url must be a public https URL")
	}
	return nil
}

// Reply sends a free message into a conversation. WhatsApp allows it only
// within 24 hours of the customer's last message.
func (u *Inbox) Reply(ctx context.Context, tenantID, conversationID string, r Reply) (*entities.ChatMessage, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	c, err := u.conversation(ctx, tenantID, conversationID)
	if err != nil {
		return nil, err
	}
	now := u.now().UTC()
	if !c.WindowOpen(now) {
		return nil, ErrWindowClosed
	}
	p, err := u.repo.GetProvider(ctx, tenantID, c.ProviderID, true)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	d, err := u.gateway.Driver(p)
	if err != nil {
		return nil, err
	}
	if r.Type != qontak.MessageText {
		// Qontak sends media only from its own storage.
		hosted, err := u.gateway.rehost(ctx, p.Kind, d, r.MediaURL, "")
		if err != nil {
			return nil, err
		}
		r.MediaURL = hosted
	}
	id := u.newID()
	statusURL := ""
	if p.Kind.Or0() == entities.KindTwilio && u.publicURL != nil {
		statusURL = StatusURL(u.publicURL(), p.ID)
	}
	cctx, cancel := withTimeout(ctx)
	defer cancel()
	sent, err := d.Reply(cctx, p.ChannelIntegrationID, channels.Reply{
		ToNumber: c.CustomerNumber, RoomID: c.RoomID, Cloud: c.Cloud || p.Cloud,
		Type: r.Type, Text: r.Text, MediaURL: r.MediaURL, LocalID: id, StatusURL: statusURL,
	})
	if err != nil {
		v := classify(err)
		if isValidation(err) {
			return nil, invalid("%s", err.Error())
		}
		if v.unknown {
			return nil, providerError(p.Kind, errUnknown{err})
		}
		return nil, providerError(p.Kind, err)
	}
	cm := &entities.ChatMessage{
		ID: id, TenantID: tenantID, QontakID: cmp.Or(sent.ID, id), Direction: entities.DirectionOutbound,
		Type: r.Type, Text: r.Text, MediaURL: cmp.Or(sent.URL, r.MediaURL),
		Status: entities.StatusPending, CreatedAt: now, UpdatedAt: now,
	}
	if _, _, err := u.repo.RecordMessage(ctx, repositories.InboundMessage{
		TenantID: tenantID, ProviderID: p.ID, ConversationID: c.ID, RoomID: c.RoomID,
		CustomerNumber: c.CustomerNumber, Cloud: c.Cloud, Message: cm,
	}); err != nil {
		// It went: say so rather than invite a second send.
		slog.Error("whatsapp: a reply was sent but not recorded", "conversation_id", c.ID, "error", err)
	}
	return cm, nil
}

// errUnknown words a reply whose answer never came.
type errUnknown struct{ err error }

func (e errUnknown) Error() string { return unknownOutcome }
func (e errUnknown) Unwrap() error { return e.err }
