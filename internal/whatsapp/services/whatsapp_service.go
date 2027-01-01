// Package services exposes WhatsApp over Connect.
//
// Access is decided by the RBAC interceptor from the procedure table in
// internal/auth/middlewares/policy.go. The tenant is always the one the
// caller is acting in, never one named in the request.
package services

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/api/panmail/v1/panmailv1connect"
	authmiddlewares "github.com/gsoultan/panmail/internal/auth/middlewares"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/usecases"
)

type whatsAppService struct {
	providers *usecases.Providers
	templates *usecases.Templates
	sends     *usecases.Sends
	inbox     *usecases.Inbox
	now       func() time.Time
}

// NewWhatsAppService builds the service.
func NewWhatsAppService(providers *usecases.Providers, templates *usecases.Templates, sends *usecases.Sends, inbox *usecases.Inbox) panmailv1connect.WhatsAppServiceHandler {
	return &whatsAppService{providers: providers, templates: templates, sends: sends, inbox: inbox, now: time.Now}
}

func mapError(err error) error {
	var (
		inv *usecases.InvalidError
		qe  *usecases.ProviderError
	)
	switch {
	case errors.As(err, &inv):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.As(err, &qe):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, usecases.ErrProviderNotFound), errors.Is(err, usecases.ErrMessageNotFound),
		errors.Is(err, usecases.ErrTemplateNotFound), errors.Is(err, usecases.ErrConversationNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, usecases.ErrIdempotencyConflict):
		return connect.NewError(connect.CodeAlreadyExists, err)
	case errors.Is(err, usecases.ErrEncryptionUnavailable), errors.Is(err, usecases.ErrWindowClosed),
		errors.Is(err, usecases.ErrNoPublicURL), errors.Is(err, usecases.ErrNotMediaHost):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	}
	slog.Error("whatsapp: request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("whatsapp: internal error"))
}

func ts(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func fromTS(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

func tenant(ctx context.Context) string { return authmiddlewares.GetTenantID(ctx) }

// --- providers --------------------------------------------------------------

func providerToProto(p *entities.Provider) *panmailv1.WhatsAppProvider {
	return &panmailv1.WhatsAppProvider{
		Id: p.ID, Name: p.Name, Kind: panmailv1.WhatsAppProviderKind(p.Kind.Or0()), ClientId: p.ClientID, BaseUrl: p.BaseURL,
		ChannelIntegrationId: p.ChannelIntegrationID, PhoneNumber: p.PhoneNumber,
		AccountName: p.AccountName, Cloud: p.Cloud, RateLimitPerMinute: int32(p.RateLimitPerMinute),
		WebhookConnected: !p.WebhookConnectedAt.IsZero(), WebhookConnectedAt: ts(p.WebhookConnectedAt),
		WebhookBaseUrl: p.WebhookBaseURL,
		Health:         panmailv1.WhatsAppProviderHealth(p.Health), HealthSince: ts(p.HealthSince),
		HealthNote: p.HealthNote, CreatedAt: ts(p.CreatedAt), UpdatedAt: ts(p.UpdatedAt),
	}
}

func providerFromProto(in *panmailv1.WhatsAppProvider) *entities.Provider {
	return &entities.Provider{
		ID: in.GetId(), Name: in.GetName(), Kind: entities.Kind(in.GetKind()),
		ClientID: in.GetClientId(), ClientSecret: in.GetClientSecret(), SigningSecret: in.GetSigningSecret(),
		BaseURL: in.GetBaseUrl(), ChannelIntegrationID: in.GetChannelIntegrationId(),
		RateLimitPerMinute: int(in.GetRateLimitPerMinute()),
	}
}

func (s *whatsAppService) DiscoverWhatsAppNumbers(ctx context.Context, req *connect.Request[panmailv1.DiscoverWhatsAppNumbersRequest]) (*connect.Response[panmailv1.DiscoverWhatsAppNumbersResponse], error) {
	m := req.Msg
	nums, err := s.providers.Discover(ctx, tenant(ctx), m.GetProviderId(), usecases.Credentials{
		Kind: entities.Kind(m.GetKind()), ClientID: m.GetClientId(), ClientSecret: m.GetClientSecret(), BaseURL: m.GetBaseUrl(),
	})
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppNumber, len(nums))
	for i, n := range nums {
		out[i] = &panmailv1.WhatsAppNumber{
			ChannelIntegrationId: n.ChannelIntegrationID, PhoneNumber: n.PhoneNumber,
			AccountName: n.AccountName, Cloud: n.Cloud,
		}
	}
	return connect.NewResponse(&panmailv1.DiscoverWhatsAppNumbersResponse{Numbers: out}), nil
}

func (s *whatsAppService) ListWhatsAppProviders(ctx context.Context, _ *connect.Request[panmailv1.ListWhatsAppProvidersRequest]) (*connect.Response[panmailv1.ListWhatsAppProvidersResponse], error) {
	list, err := s.providers.List(ctx, tenant(ctx))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppProvider, len(list))
	for i, p := range list {
		out[i] = providerToProto(p)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppProvidersResponse{Providers: out}), nil
}

func (s *whatsAppService) GetWhatsAppProvider(ctx context.Context, req *connect.Request[panmailv1.GetWhatsAppProviderRequest]) (*connect.Response[panmailv1.GetWhatsAppProviderResponse], error) {
	p, err := s.providers.Get(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.GetWhatsAppProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *whatsAppService) CreateWhatsAppProvider(ctx context.Context, req *connect.Request[panmailv1.CreateWhatsAppProviderRequest]) (*connect.Response[panmailv1.CreateWhatsAppProviderResponse], error) {
	in := req.Msg.GetProvider()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider is required"))
	}
	p, err := s.providers.Create(ctx, tenant(ctx), providerFromProto(in))
	if err != nil {
		return nil, mapError(err)
	}
	slog.Info("whatsapp provider created", "tenant_id", tenant(ctx), "provider_id", p.ID, "number", p.PhoneNumber)
	return connect.NewResponse(&panmailv1.CreateWhatsAppProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *whatsAppService) UpdateWhatsAppProvider(ctx context.Context, req *connect.Request[panmailv1.UpdateWhatsAppProviderRequest]) (*connect.Response[panmailv1.UpdateWhatsAppProviderResponse], error) {
	in := req.Msg.GetProvider()
	if in == nil || in.GetId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider with an id is required"))
	}
	p, err := s.providers.Update(ctx, tenant(ctx), providerFromProto(in))
	if err != nil {
		return nil, mapError(err)
	}
	slog.Info("whatsapp provider updated", "tenant_id", tenant(ctx), "provider_id", p.ID, "secret_replaced", in.GetClientSecret() != "")
	return connect.NewResponse(&panmailv1.UpdateWhatsAppProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *whatsAppService) DeleteWhatsAppProvider(ctx context.Context, req *connect.Request[panmailv1.DeleteWhatsAppProviderRequest]) (*connect.Response[panmailv1.DeleteWhatsAppProviderResponse], error) {
	if err := s.providers.Delete(ctx, tenant(ctx), req.Msg.GetId()); err != nil {
		return nil, mapError(err)
	}
	slog.Info("whatsapp provider deleted", "tenant_id", tenant(ctx), "provider_id", req.Msg.GetId())
	return connect.NewResponse(&panmailv1.DeleteWhatsAppProviderResponse{}), nil
}

func (s *whatsAppService) VerifyWhatsAppProvider(ctx context.Context, req *connect.Request[panmailv1.VerifyWhatsAppProviderRequest]) (*connect.Response[panmailv1.VerifyWhatsAppProviderResponse], error) {
	r, err := s.providers.Verify(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.VerifyWhatsAppProviderResponse{
		Ok: r.OK, ErrorMessage: map[bool]string{false: r.Message}[r.OK], Provider: providerToProto(r.Provider),
	}), nil
}

func (s *whatsAppService) ConnectWhatsAppWebhooks(ctx context.Context, req *connect.Request[panmailv1.ConnectWhatsAppWebhooksRequest]) (*connect.Response[panmailv1.ConnectWhatsAppWebhooksResponse], error) {
	setup, err := s.providers.ConnectWebhooks(ctx, tenant(ctx), req.Msg.GetProviderId())
	if err != nil {
		return nil, mapError(err)
	}
	p := setup.Provider
	slog.Info("whatsapp webhooks connected", "tenant_id", tenant(ctx), "provider_id", p.ID, "base_url", p.WebhookBaseURL)
	return connect.NewResponse(&panmailv1.ConnectWhatsAppWebhooksResponse{
		Provider: providerToProto(p), WebhookUrl: setup.URL, VerifyToken: setup.VerifyToken, StatusUrl: setup.StatusURL,
	}), nil
}

// --- templates --------------------------------------------------------------

func templatesToProto(list []*entities.Template) []*panmailv1.WhatsAppTemplate {
	out := make([]*panmailv1.WhatsAppTemplate, len(list))
	for i, t := range list {
		out[i] = &panmailv1.WhatsAppTemplate{
			Id: t.ID, ProviderId: t.ProviderID, Name: t.Name, Language: t.Language, Category: t.Category,
			Status: t.Status, Body: t.Body, HeaderJson: t.Header, Footer: t.Footer, ButtonsJson: t.Buttons,
			Variables: int32(t.Variables), UpdatedAt: ts(t.UpdatedAt),
		}
	}
	return out
}

func (s *whatsAppService) ListWhatsAppTemplates(ctx context.Context, req *connect.Request[panmailv1.ListWhatsAppTemplatesRequest]) (*connect.Response[panmailv1.ListWhatsAppTemplatesResponse], error) {
	list, err := s.templates.List(ctx, tenant(ctx), req.Msg.GetProviderId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppTemplatesResponse{Templates: templatesToProto(list)}), nil
}

func (s *whatsAppService) SyncWhatsAppTemplates(ctx context.Context, req *connect.Request[panmailv1.SyncWhatsAppTemplatesRequest]) (*connect.Response[panmailv1.SyncWhatsAppTemplatesResponse], error) {
	list, err := s.templates.Sync(ctx, tenant(ctx), req.Msg.GetProviderId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.SyncWhatsAppTemplatesResponse{Templates: templatesToProto(list)}), nil
}

func (s *whatsAppService) CreateWhatsAppTemplate(ctx context.Context, req *connect.Request[panmailv1.CreateWhatsAppTemplateRequest]) (*connect.Response[panmailv1.CreateWhatsAppTemplateResponse], error) {
	m := req.Msg
	if err := s.templates.Create(ctx, tenant(ctx), m.GetProviderId(), usecases.NewTemplate{
		Name: m.GetName(), Category: m.GetCategory(), Language: m.GetLanguage(), Body: m.GetBody(),
		BodyExamples: m.GetBodyExamples(), HeaderText: m.GetHeaderText(), Footer: m.GetFooter(),
	}); err != nil {
		return nil, mapError(err)
	}
	slog.Info("whatsapp template submitted", "tenant_id", tenant(ctx), "provider_id", m.GetProviderId(), "name", m.GetName())
	return connect.NewResponse(&panmailv1.CreateWhatsAppTemplateResponse{}), nil
}

// --- sends ------------------------------------------------------------------

func deliveryToProto(d *entities.Delivery) *panmailv1.WhatsAppDelivery {
	out := &panmailv1.WhatsAppDelivery{
		Id: d.ID, MessageId: d.MessageID, ProviderId: d.ProviderID, ToNumber: d.ToNumber, ToName: d.ToName,
		Outcome: panmailv1.WhatsAppOutcome(d.Outcome), Status: panmailv1.WhatsAppStatus(d.Status),
		StatusAt: ts(d.StatusAt), Attempts: int32(d.Attempts), BroadcastId: d.BroadcastID,
		WhatsappMessageId: d.WaMessageID, HttpStatus: int32(max(d.HTTPStatus, 0)), ErrorMessage: d.ErrorText,
		CreatedAt: ts(d.CreatedAt), UpdatedAt: ts(d.UpdatedAt),
	}
	if d.Outcome == entities.OutcomeRetrying {
		out.NextAttemptAt = ts(d.NextAttemptAt)
	}
	return out
}

func messageToProto(m *entities.Message, ds []*entities.Delivery) *panmailv1.WhatsAppMessage {
	out := &panmailv1.WhatsAppMessage{
		Id: m.ID, ProviderId: m.ProviderID, IdempotencyKey: m.IdempotencyKey, Name: m.Name,
		Mode: panmailv1.WhatsAppSendMode(m.Mode), TemplateId: m.TemplateID, TemplateName: m.TemplateName,
		Language: m.Language, Recipients: int32(m.Recipients), BroadcastId: m.BroadcastID,
		BulkState: panmailv1.WhatsAppBulkState(m.BulkState), BulkError: m.BulkError,
		SendAt: ts(m.SendAt), Metadata: m.Metadata, CreatedAt: ts(m.CreatedAt),
	}
	for _, d := range ds {
		out.Deliveries = append(out.Deliveries, deliveryToProto(d))
	}
	return out
}

func (s *whatsAppService) SendWhatsApp(ctx context.Context, req *connect.Request[panmailv1.SendWhatsAppRequest]) (*connect.Response[panmailv1.SendWhatsAppResponse], error) {
	m := req.Msg
	in := usecases.SendInput{
		ProviderID: m.GetProviderId(), TemplateID: m.GetTemplateId(), Language: m.GetLanguage(),
		Name: m.GetName(), Mode: entities.Mode(m.GetMode()), HeaderFormat: m.GetHeaderFormat(),
		SendAt: fromTS(m.GetSendAt()), IdempotencyKey: m.GetIdempotencyKey(), Metadata: m.GetMetadata(),
	}
	for _, r := range m.GetRecipients() {
		in.Recipients = append(in.Recipients, usecases.Recipient{Number: r.GetNumber(), Name: r.GetName(), Values: r.GetValues()})
	}
	for _, h := range m.GetHeaderParams() {
		in.HeaderParams = append(in.HeaderParams, channels.KeyValue{Key: h.GetKey(), Value: h.GetValue()})
	}
	for _, b := range m.GetButtons() {
		in.Buttons = append(in.Buttons, channels.Button{Index: b.GetIndex(), Type: b.GetType(), Value: b.GetValue()})
	}
	res, err := s.sends.Send(ctx, tenant(ctx), in)
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.SendWhatsAppResponse{
		Message: messageToProto(res.Message, res.Deliveries), Duplicate: res.Duplicate,
	}), nil
}

func (s *whatsAppService) GetWhatsAppMessage(ctx context.Context, req *connect.Request[panmailv1.GetWhatsAppMessageRequest]) (*connect.Response[panmailv1.GetWhatsAppMessageResponse], error) {
	m, ds, err := s.sends.Get(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	out := messageToProto(m, ds)
	rs := s.sends.Responses(ctx, tenant(ctx), m.ID)
	out.Responses = responses.Of(rs, "")
	for _, d := range out.Deliveries {
		d.Responses = responses.Of(rs, d.Id)
	}
	return connect.NewResponse(&panmailv1.GetWhatsAppMessageResponse{Message: out}), nil
}

func (s *whatsAppService) ListWhatsAppMessages(ctx context.Context, req *connect.Request[panmailv1.ListWhatsAppMessagesRequest]) (*connect.Response[panmailv1.ListWhatsAppMessagesResponse], error) {
	list, err := s.sends.Messages(ctx, tenant(ctx), req.Msg.GetProviderId(), int(req.Msg.GetPageSize()), fromTS(req.Msg.GetBefore()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppMessage, len(list))
	for i, m := range list {
		out[i] = messageToProto(m, nil)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppMessagesResponse{Messages: out}), nil
}

func (s *whatsAppService) ListWhatsAppDeliveries(ctx context.Context, req *connect.Request[panmailv1.ListWhatsAppDeliveriesRequest]) (*connect.Response[panmailv1.ListWhatsAppDeliveriesResponse], error) {
	m := req.Msg
	q := usecases.DeliveryQuery{PageToken: m.GetPageToken()}
	q.ProviderID, q.MessageID, q.Number = m.GetProviderId(), m.GetMessageId(), m.GetNumber()
	q.From, q.To, q.Limit = fromTS(m.GetFrom()), fromTS(m.GetTo()), int(m.GetPageSize())
	for _, o := range m.GetOutcomes() {
		q.Outcomes = append(q.Outcomes, entities.Outcome(o))
	}
	for _, st := range m.GetStatuses() {
		q.Statuses = append(q.Statuses, entities.Status(st))
	}
	ds, next, err := s.sends.Deliveries(ctx, tenant(ctx), q)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppDelivery, len(ds))
	for i, d := range ds {
		out[i] = deliveryToProto(d)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppDeliveriesResponse{Deliveries: out, NextPageToken: next}), nil
}

func (s *whatsAppService) RetryWhatsAppDeliveries(ctx context.Context, req *connect.Request[panmailv1.RetryWhatsAppDeliveriesRequest]) (*connect.Response[panmailv1.RetryWhatsAppDeliveriesResponse], error) {
	n, err := s.sends.Retry(ctx, tenant(ctx), req.Msg.GetIds())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.RetryWhatsAppDeliveriesResponse{Requeued: int32(n)}), nil
}

func (s *whatsAppService) GetWhatsAppReport(ctx context.Context, req *connect.Request[panmailv1.GetWhatsAppReportRequest]) (*connect.Response[panmailv1.GetWhatsAppReportResponse], error) {
	c, err := s.sends.Report(ctx, tenant(ctx), req.Msg.GetProviderId(), fromTS(req.Msg.GetFrom()), fromTS(req.Msg.GetTo()))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.GetWhatsAppReportResponse{Report: &panmailv1.WhatsAppReport{
		Total: c.Total, Queued: c.Queued, Retrying: c.Retrying, Accepted: c.Accepted, Failed: c.Failed,
		Sent: c.Sent, Delivered: c.Delivered, Read: c.Read, WhatsappFailed: c.WaFailed,
	}}), nil
}

// --- inbox ------------------------------------------------------------------

func (s *whatsAppService) conversationToProto(c *entities.Conversation) *panmailv1.WhatsAppConversation {
	return &panmailv1.WhatsAppConversation{
		Id: c.ID, ProviderId: c.ProviderID, RoomId: c.RoomID, CustomerNumber: c.CustomerNumber,
		CustomerName: c.CustomerName, LastInboundAt: ts(c.LastInboundAt), LastMessageAt: ts(c.LastMessageAt),
		LastPreview: c.LastPreview, Unread: int32(c.Unread),
		WindowOpen: c.WindowOpen(s.now()), WindowClosesAt: ts(c.WindowClosesAt()),
	}
}

func chatToProto(m *entities.ChatMessage) *panmailv1.WhatsAppChatMessage {
	return &panmailv1.WhatsAppChatMessage{
		Id: m.ID, ConversationId: m.ConversationID, Direction: panmailv1.WhatsAppDirection(m.Direction),
		SenderName: m.SenderName, Type: m.Type, Text: m.Text, MediaUrl: m.MediaURL,
		Status: panmailv1.WhatsAppStatus(m.Status), ErrorMessage: m.ErrorText, CreatedAt: ts(m.CreatedAt),
	}
}

func (s *whatsAppService) ListWhatsAppConversations(ctx context.Context, req *connect.Request[panmailv1.ListWhatsAppConversationsRequest]) (*connect.Response[panmailv1.ListWhatsAppConversationsResponse], error) {
	m := req.Msg
	list, err := s.inbox.Conversations(ctx, tenant(ctx), m.GetProviderId(), m.GetQuery(), int(m.GetPageSize()), fromTS(m.GetBefore()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppConversation, len(list))
	for i, c := range list {
		out[i] = s.conversationToProto(c)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppConversationsResponse{Conversations: out}), nil
}

func (s *whatsAppService) ListWhatsAppChatMessages(ctx context.Context, req *connect.Request[panmailv1.ListWhatsAppChatMessagesRequest]) (*connect.Response[panmailv1.ListWhatsAppChatMessagesResponse], error) {
	m := req.Msg
	c, msgs, err := s.inbox.Messages(ctx, tenant(ctx), m.GetConversationId(), int(m.GetPageSize()), fromTS(m.GetBefore()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppChatMessage, len(msgs))
	for i, cm := range msgs {
		cm.ConversationID = c.ID
		out[i] = chatToProto(cm)
	}
	return connect.NewResponse(&panmailv1.ListWhatsAppChatMessagesResponse{Conversation: s.conversationToProto(c), Messages: out}), nil
}

func (s *whatsAppService) GetWhatsAppHistory(ctx context.Context, req *connect.Request[panmailv1.GetWhatsAppHistoryRequest]) (*connect.Response[panmailv1.GetWhatsAppHistoryResponse], error) {
	h, err := s.inbox.History(ctx, tenant(ctx), req.Msg.GetProviderId(), req.Msg.GetNumber(), req.Msg.GetQuery())
	if err != nil {
		return nil, mapError(err)
	}
	out := &panmailv1.GetWhatsAppHistoryResponse{Number: h.Number, CustomerName: h.CustomerName}
	for _, c := range h.Conversations {
		out.Conversations = append(out.Conversations, s.conversationToProto(c))
	}
	for _, it := range h.Items {
		out.Items = append(out.Items, &panmailv1.WhatsAppHistoryItem{
			Id: it.ID, ProviderId: it.ProviderID, ConversationId: it.ConversationID, MessageId: it.MessageID,
			Direction: panmailv1.WhatsAppDirection(it.Direction), Type: it.Type, Text: it.Text, MediaUrl: it.MediaURL,
			TemplateName: it.TemplateName, Outcome: panmailv1.WhatsAppOutcome(it.Outcome),
			Status: panmailv1.WhatsAppStatus(it.Status), ErrorMessage: it.ErrorText, CreatedAt: ts(it.CreatedAt),
		})
	}
	return connect.NewResponse(out), nil
}

func (s *whatsAppService) SearchWhatsAppMessages(ctx context.Context, req *connect.Request[panmailv1.SearchWhatsAppMessagesRequest]) (*connect.Response[panmailv1.SearchWhatsAppMessagesResponse], error) {
	m := req.Msg
	hits, err := s.inbox.Search(ctx, tenant(ctx), m.GetProviderId(), m.GetQuery(), int(m.GetPageSize()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.WhatsAppSearchHit, len(hits))
	for i, h := range hits {
		h.Message.ConversationID = h.Conversation.ID
		out[i] = &panmailv1.WhatsAppSearchHit{Message: chatToProto(h.Message), Conversation: s.conversationToProto(h.Conversation)}
	}
	return connect.NewResponse(&panmailv1.SearchWhatsAppMessagesResponse{Hits: out}), nil
}

func (s *whatsAppService) ReplyWhatsApp(ctx context.Context, req *connect.Request[panmailv1.ReplyWhatsAppRequest]) (*connect.Response[panmailv1.ReplyWhatsAppResponse], error) {
	m := req.Msg
	cm, err := s.inbox.Reply(ctx, tenant(ctx), m.GetConversationId(), usecases.Reply{
		Type: m.GetType(), Text: m.GetText(), MediaURL: m.GetMediaUrl(),
	})
	if err != nil {
		return nil, mapError(err)
	}
	cm.ConversationID = m.GetConversationId()
	return connect.NewResponse(&panmailv1.ReplyWhatsAppResponse{Message: chatToProto(cm)}), nil
}

func (s *whatsAppService) UploadWhatsAppMedia(ctx context.Context, req *connect.Request[panmailv1.UploadWhatsAppMediaRequest]) (*connect.Response[panmailv1.UploadWhatsAppMediaResponse], error) {
	m := req.Msg
	url, err := s.providers.UploadMedia(ctx, tenant(ctx), m.GetProviderId(), m.GetFileName(), m.GetContent())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.UploadWhatsAppMediaResponse{Url: url}), nil
}

func (s *whatsAppService) MarkWhatsAppConversationRead(ctx context.Context, req *connect.Request[panmailv1.MarkWhatsAppConversationReadRequest]) (*connect.Response[panmailv1.MarkWhatsAppConversationReadResponse], error) {
	if err := s.inbox.MarkRead(ctx, tenant(ctx), req.Msg.GetConversationId()); err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.MarkWhatsAppConversationReadResponse{}), nil
}
