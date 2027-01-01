// Package services exposes Telegram over Connect.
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
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/usecases"
)

type telegramService struct {
	bots  *usecases.Bots
	sends *usecases.Sends
	inbox *usecases.Inbox
}

// NewTelegramService builds the service.
func NewTelegramService(bots *usecases.Bots, sends *usecases.Sends, inbox *usecases.Inbox) panmailv1connect.TelegramServiceHandler {
	return &telegramService{bots: bots, sends: sends, inbox: inbox}
}

func mapError(err error) error {
	var (
		inv *usecases.InvalidError
		tg  *usecases.TelegramError
	)
	switch {
	case errors.As(err, &inv):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.As(err, &tg):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, usecases.ErrBotNotFound), errors.Is(err, usecases.ErrMessageNotFound),
		errors.Is(err, usecases.ErrMediaNotFound), errors.Is(err, usecases.ErrConversationNotFound),
		errors.Is(err, usecases.ErrChatMessageNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, usecases.ErrIdempotencyConflict):
		return connect.NewError(connect.CodeAlreadyExists, err)
	case errors.Is(err, usecases.ErrEncryptionUnavailable), errors.Is(err, usecases.ErrNoPublicURL),
		errors.Is(err, usecases.ErrChatBlocked), errors.Is(err, usecases.ErrNoFile):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	}
	slog.Error("telegram: request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("telegram: internal error"))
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

// --- conversions --------------------------------------------------------------

func botToProto(b *entities.Bot) *panmailv1.TelegramBot {
	return &panmailv1.TelegramBot{
		Id: b.ID, Name: b.Name, TelegramId: b.TelegramID, Username: b.Username, FirstName: b.FirstName,
		CanJoinGroups: b.CanJoinGroups, CanReadAllGroupMessages: b.CanReadAllGroupMessages,
		RateLimitPerSecond: int32(b.RateLimitPerSecond),
		WebhookConnected:   !b.WebhookConnectedAt.IsZero(), WebhookConnectedAt: ts(b.WebhookConnectedAt),
		WebhookBaseUrl: b.WebhookBaseURL,
		Health:         panmailv1.TelegramBotHealth(b.Health), HealthSince: ts(b.HealthSince), HealthNote: b.HealthNote,
		CreatedAt: ts(b.CreatedAt), UpdatedAt: ts(b.UpdatedAt),
	}
}

var typeNames = map[panmailv1.TelegramMediaType]string{
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_TEXT:      "text",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_PHOTO:     "photo",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_DOCUMENT:  "document",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_VIDEO:     "video",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_AUDIO:     "audio",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_VOICE:     "voice",
	panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_ANIMATION: "animation",
}

func typeFromName(s string) panmailv1.TelegramMediaType {
	for k, v := range typeNames {
		if v == s {
			return k
		}
	}
	return panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_UNSPECIFIED
}

func contentFromProto(c *panmailv1.TelegramContent) entities.Content {
	out := entities.Content{
		Type: typeNames[c.GetType()], Text: c.GetText(), MediaURL: c.GetMediaUrl(), MediaID: c.GetMediaId(),
		Silent: c.GetSilent(), ProtectContent: c.GetProtectContent(), DisableLinkPreview: c.GetDisableLinkPreview(),
	}
	if c.GetType() != panmailv1.TelegramMediaType_TELEGRAM_MEDIA_TYPE_UNSPECIFIED && out.Type == "" {
		out.Type = "unknown"
	}
	switch c.GetParseMode() {
	case panmailv1.TelegramParseMode_TELEGRAM_PARSE_MODE_HTML:
		out.ParseMode = "HTML"
	case panmailv1.TelegramParseMode_TELEGRAM_PARSE_MODE_MARKDOWN_V2:
		out.ParseMode = "MarkdownV2"
	case panmailv1.TelegramParseMode_TELEGRAM_PARSE_MODE_UNSPECIFIED:
	default:
		out.ParseMode = "unknown"
	}
	for _, row := range c.GetButtons() {
		r := make([]entities.Button, len(row.GetButtons()))
		for i, b := range row.GetButtons() {
			r[i] = entities.Button{Text: b.GetText(), URL: b.GetUrl(), CallbackData: b.GetCallbackData()}
		}
		out.Buttons = append(out.Buttons, r)
	}
	return out
}

func contentToProto(c entities.Content) *panmailv1.TelegramContent {
	out := &panmailv1.TelegramContent{
		Type: typeFromName(c.Type), Text: c.Text, MediaUrl: c.MediaURL, MediaId: c.MediaID,
		Silent: c.Silent, ProtectContent: c.ProtectContent, DisableLinkPreview: c.DisableLinkPreview,
	}
	switch c.ParseMode {
	case "HTML":
		out.ParseMode = panmailv1.TelegramParseMode_TELEGRAM_PARSE_MODE_HTML
	case "MarkdownV2":
		out.ParseMode = panmailv1.TelegramParseMode_TELEGRAM_PARSE_MODE_MARKDOWN_V2
	}
	for _, row := range c.Buttons {
		r := &panmailv1.TelegramButtonRow{}
		for _, b := range row {
			r.Buttons = append(r.Buttons, &panmailv1.TelegramButton{Text: b.Text, Url: b.URL, CallbackData: b.CallbackData})
		}
		out.Buttons = append(out.Buttons, r)
	}
	return out
}

func deliveryToProto(d *entities.Delivery) *panmailv1.TelegramDelivery {
	out := &panmailv1.TelegramDelivery{
		Id: d.ID, MessageId: d.MessageID, BotId: d.BotID, ChatId: d.ChatID, ChatName: d.ChatName,
		Outcome: panmailv1.TelegramOutcome(d.Outcome), Failure: panmailv1.TelegramFailure(d.Failure),
		Attempts: int32(d.Attempts), TelegramMessageId: d.TelegramMessageID, HttpStatus: int32(d.HTTPStatus),
		ErrorMessage: d.ErrorText, SentAt: ts(d.SentAt), CreatedAt: ts(d.CreatedAt), UpdatedAt: ts(d.UpdatedAt),
	}
	if !d.Outcome.Final() {
		out.NextAttemptAt = ts(d.NextAttemptAt)
	}
	return out
}

func messageToProto(m *entities.Message, ds []*entities.Delivery) *panmailv1.TelegramMessage {
	out := &panmailv1.TelegramMessage{
		Id: m.ID, BotId: m.BotID, IdempotencyKey: m.IdempotencyKey, Name: m.Name,
		Content: contentToProto(m.Content), FileName: m.FileName, Recipients: int32(m.Recipients),
		Metadata: m.Metadata, CreatedAt: ts(m.CreatedAt),
	}
	for _, d := range ds {
		out.Deliveries = append(out.Deliveries, deliveryToProto(d))
	}
	return out
}

func conversationToProto(c *entities.Conversation) *panmailv1.TelegramConversation {
	return &panmailv1.TelegramConversation{
		Id: c.ID, BotId: c.BotID, ChatId: c.ChatID, ChatType: c.ChatType, Title: c.Title, Username: c.Username,
		MemberStatus: c.MemberStatus, Blocked: c.Blocked(), LastInboundAt: ts(c.LastInboundAt),
		LastMessageAt: ts(c.LastMessageAt), LastPreview: c.LastPreview, Unread: int32(c.Unread),
		CreatedAt: ts(c.CreatedAt),
	}
}

func chatMessageToProto(m *entities.ChatMessage) *panmailv1.TelegramChatMessage {
	return &panmailv1.TelegramChatMessage{
		Id: m.ID, ConversationId: m.ConversationID, Direction: panmailv1.TelegramDirection(m.Direction),
		TelegramMessageId: m.TelegramMessageID, SenderName: m.SenderName, SenderUsername: m.SenderUsername,
		Type: m.Type, Text: m.Text, HasFile: m.FileID != "", FileName: m.FileName, MimeType: m.MimeType,
		FileSize: m.FileSize, ReplyToMessageId: m.ReplyToMessageID, Edited: m.Edited, DeliveryId: m.DeliveryID,
		Outcome: panmailv1.TelegramOutcome(m.Outcome), ErrorMessage: m.ErrorText, CreatedAt: ts(m.CreatedAt),
	}
}

// --- bots -------------------------------------------------------------------

func (s *telegramService) ListTelegramBots(ctx context.Context, _ *connect.Request[panmailv1.ListTelegramBotsRequest]) (*connect.Response[panmailv1.ListTelegramBotsResponse], error) {
	list, err := s.bots.List(ctx, tenant(ctx))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramBot, len(list))
	for i, b := range list {
		out[i] = botToProto(b)
	}
	return connect.NewResponse(&panmailv1.ListTelegramBotsResponse{Bots: out}), nil
}

func (s *telegramService) GetTelegramBot(ctx context.Context, req *connect.Request[panmailv1.GetTelegramBotRequest]) (*connect.Response[panmailv1.GetTelegramBotResponse], error) {
	b, err := s.bots.Get(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.GetTelegramBotResponse{Bot: botToProto(b)}), nil
}

func botFromProto(in *panmailv1.TelegramBot) *entities.Bot {
	return &entities.Bot{
		ID: in.GetId(), Name: in.GetName(), Token: in.GetToken(), RateLimitPerSecond: int(in.GetRateLimitPerSecond()),
	}
}

func (s *telegramService) CreateTelegramBot(ctx context.Context, req *connect.Request[panmailv1.CreateTelegramBotRequest]) (*connect.Response[panmailv1.CreateTelegramBotResponse], error) {
	b, err := s.bots.Create(ctx, tenant(ctx), botFromProto(req.Msg.GetBot()))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.CreateTelegramBotResponse{Bot: botToProto(b)}), nil
}

func (s *telegramService) UpdateTelegramBot(ctx context.Context, req *connect.Request[panmailv1.UpdateTelegramBotRequest]) (*connect.Response[panmailv1.UpdateTelegramBotResponse], error) {
	b, err := s.bots.Update(ctx, tenant(ctx), botFromProto(req.Msg.GetBot()))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.UpdateTelegramBotResponse{Bot: botToProto(b)}), nil
}

func (s *telegramService) DeleteTelegramBot(ctx context.Context, req *connect.Request[panmailv1.DeleteTelegramBotRequest]) (*connect.Response[panmailv1.DeleteTelegramBotResponse], error) {
	if err := s.bots.Delete(ctx, tenant(ctx), req.Msg.GetId()); err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.DeleteTelegramBotResponse{}), nil
}

func (s *telegramService) VerifyTelegramBot(ctx context.Context, req *connect.Request[panmailv1.VerifyTelegramBotRequest]) (*connect.Response[panmailv1.VerifyTelegramBotResponse], error) {
	r, err := s.bots.Verify(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	out := &panmailv1.VerifyTelegramBotResponse{Ok: r.OK, ErrorMessage: r.Message, Bot: botToProto(r.Bot)}
	if r.Webhook != nil {
		out.Webhook = &panmailv1.TelegramWebhookInfo{
			Url: r.Webhook.URL, PendingUpdateCount: int32(r.Webhook.PendingUpdateCount),
			LastErrorAt: ts(r.Webhook.LastErrorAt), LastErrorMessage: r.Webhook.LastErrorMessage,
			PointsHere: r.Webhook.PointsHere,
		}
	}
	return connect.NewResponse(out), nil
}

func (s *telegramService) ConnectTelegramWebhook(ctx context.Context, req *connect.Request[panmailv1.ConnectTelegramWebhookRequest]) (*connect.Response[panmailv1.ConnectTelegramWebhookResponse], error) {
	b, err := s.bots.ConnectWebhook(ctx, tenant(ctx), req.Msg.GetBotId(), req.Msg.GetDropPendingUpdates())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ConnectTelegramWebhookResponse{
		Bot: botToProto(b), WebhookUrl: usecases.WebhookURL(b.WebhookBaseURL, b.ID),
	}), nil
}

func (s *telegramService) DisconnectTelegramWebhook(ctx context.Context, req *connect.Request[panmailv1.DisconnectTelegramWebhookRequest]) (*connect.Response[panmailv1.DisconnectTelegramWebhookResponse], error) {
	b, err := s.bots.DisconnectWebhook(ctx, tenant(ctx), req.Msg.GetBotId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.DisconnectTelegramWebhookResponse{Bot: botToProto(b)}), nil
}

func (s *telegramService) UploadTelegramMedia(ctx context.Context, req *connect.Request[panmailv1.UploadTelegramMediaRequest]) (*connect.Response[panmailv1.UploadTelegramMediaResponse], error) {
	m := req.Msg
	md, err := s.bots.UploadMedia(ctx, tenant(ctx), m.GetBotId(), m.GetFileName(), m.GetContentType(), m.GetContent())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.UploadTelegramMediaResponse{MediaId: md.ID, Size: md.Size}), nil
}

// --- sends ------------------------------------------------------------------

func (s *telegramService) SendTelegram(ctx context.Context, req *connect.Request[panmailv1.SendTelegramRequest]) (*connect.Response[panmailv1.SendTelegramResponse], error) {
	m := req.Msg
	in := usecases.SendInput{
		BotID: m.GetBotId(), Content: contentFromProto(m.GetContent()), Name: m.GetName(),
		IdempotencyKey: m.GetIdempotencyKey(), Metadata: m.GetMetadata(),
	}
	for _, r := range m.GetRecipients() {
		in.Recipients = append(in.Recipients, usecases.Recipient{ChatID: r.GetChatId(), Name: r.GetName()})
	}
	res, err := s.sends.Send(ctx, tenant(ctx), in)
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.SendTelegramResponse{
		Message: messageToProto(res.Message, res.Deliveries), Duplicate: res.Duplicate,
	}), nil
}

func (s *telegramService) GetTelegramMessage(ctx context.Context, req *connect.Request[panmailv1.GetTelegramMessageRequest]) (*connect.Response[panmailv1.GetTelegramMessageResponse], error) {
	m, ds, err := s.sends.Get(ctx, tenant(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	out := messageToProto(m, ds)
	rs := s.sends.Responses(ctx, tenant(ctx), m.ID)
	for _, d := range out.Deliveries {
		d.Responses = responses.Of(rs, d.Id)
	}
	return connect.NewResponse(&panmailv1.GetTelegramMessageResponse{Message: out}), nil
}

func (s *telegramService) ListTelegramMessages(ctx context.Context, req *connect.Request[panmailv1.ListTelegramMessagesRequest]) (*connect.Response[panmailv1.ListTelegramMessagesResponse], error) {
	m := req.Msg
	ms, err := s.sends.Messages(ctx, tenant(ctx), m.GetBotId(), int(m.GetPageSize()), fromTS(m.GetBefore()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramMessage, len(ms))
	for i, x := range ms {
		out[i] = messageToProto(x, nil)
	}
	return connect.NewResponse(&panmailv1.ListTelegramMessagesResponse{Messages: out}), nil
}

func (s *telegramService) ListTelegramDeliveries(ctx context.Context, req *connect.Request[panmailv1.ListTelegramDeliveriesRequest]) (*connect.Response[panmailv1.ListTelegramDeliveriesResponse], error) {
	m := req.Msg
	q := usecases.DeliveryQuery{PageToken: m.GetPageToken()}
	q.BotID, q.MessageID, q.ChatID = m.GetBotId(), m.GetMessageId(), m.GetChatId()
	q.From, q.To, q.Limit = fromTS(m.GetFrom()), fromTS(m.GetTo()), int(m.GetPageSize())
	for _, o := range m.GetOutcomes() {
		q.Outcomes = append(q.Outcomes, entities.Outcome(o))
	}
	for _, f := range m.GetFailures() {
		q.Failures = append(q.Failures, entities.Failure(f))
	}
	ds, next, err := s.sends.Deliveries(ctx, tenant(ctx), q)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramDelivery, len(ds))
	for i, d := range ds {
		out[i] = deliveryToProto(d)
	}
	return connect.NewResponse(&panmailv1.ListTelegramDeliveriesResponse{Deliveries: out, NextPageToken: next}), nil
}

func (s *telegramService) RetryTelegramDeliveries(ctx context.Context, req *connect.Request[panmailv1.RetryTelegramDeliveriesRequest]) (*connect.Response[panmailv1.RetryTelegramDeliveriesResponse], error) {
	n, err := s.sends.Retry(ctx, tenant(ctx), req.Msg.GetIds())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.RetryTelegramDeliveriesResponse{Requeued: int32(n)}), nil
}

func (s *telegramService) GetTelegramReport(ctx context.Context, req *connect.Request[panmailv1.GetTelegramReportRequest]) (*connect.Response[panmailv1.GetTelegramReportResponse], error) {
	m := req.Msg
	c, err := s.sends.Report(ctx, tenant(ctx), m.GetBotId(), fromTS(m.GetFrom()), fromTS(m.GetTo()))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.GetTelegramReportResponse{Report: &panmailv1.TelegramReport{
		Total: c.Total, Queued: c.Queued, Retrying: c.Retrying, Sent: c.Sent, Failed: c.Failed,
		Blocked: c.Blocked, Received: c.Received,
	}}), nil
}

// --- inbox ------------------------------------------------------------------

func (s *telegramService) ListTelegramConversations(ctx context.Context, req *connect.Request[panmailv1.ListTelegramConversationsRequest]) (*connect.Response[panmailv1.ListTelegramConversationsResponse], error) {
	m := req.Msg
	cs, err := s.inbox.Conversations(ctx, tenant(ctx), m.GetBotId(), m.GetQuery(), int(m.GetPageSize()), fromTS(m.GetBefore()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramConversation, len(cs))
	for i, c := range cs {
		out[i] = conversationToProto(c)
	}
	return connect.NewResponse(&panmailv1.ListTelegramConversationsResponse{Conversations: out}), nil
}

func (s *telegramService) ListTelegramChatMessages(ctx context.Context, req *connect.Request[panmailv1.ListTelegramChatMessagesRequest]) (*connect.Response[panmailv1.ListTelegramChatMessagesResponse], error) {
	m := req.Msg
	conv, ms, err := s.inbox.Messages(ctx, tenant(ctx), m.GetConversationId(), int(m.GetPageSize()), fromTS(m.GetBefore()), m.GetQuery())
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramChatMessage, len(ms))
	for i, x := range ms {
		out[i] = chatMessageToProto(x)
	}
	return connect.NewResponse(&panmailv1.ListTelegramChatMessagesResponse{
		Conversation: conversationToProto(conv), Messages: out,
	}), nil
}

func (s *telegramService) SearchTelegramMessages(ctx context.Context, req *connect.Request[panmailv1.SearchTelegramMessagesRequest]) (*connect.Response[panmailv1.SearchTelegramMessagesResponse], error) {
	m := req.Msg
	hits, err := s.inbox.Search(ctx, tenant(ctx), m.GetBotId(), m.GetQuery(), int(m.GetPageSize()))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.TelegramSearchHit, len(hits))
	for i, h := range hits {
		out[i] = &panmailv1.TelegramSearchHit{Message: chatMessageToProto(h.Message), Conversation: conversationToProto(h.Conversation)}
	}
	return connect.NewResponse(&panmailv1.SearchTelegramMessagesResponse{Hits: out}), nil
}

func (s *telegramService) ReplyTelegram(ctx context.Context, req *connect.Request[panmailv1.ReplyTelegramRequest]) (*connect.Response[panmailv1.ReplyTelegramResponse], error) {
	m := req.Msg
	cm, err := s.inbox.Reply(ctx, tenant(ctx), m.GetConversationId(), contentFromProto(m.GetContent()), m.GetReplyToMessageId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ReplyTelegramResponse{Message: chatMessageToProto(cm)}), nil
}

func (s *telegramService) MarkTelegramConversationRead(ctx context.Context, req *connect.Request[panmailv1.MarkTelegramConversationReadRequest]) (*connect.Response[panmailv1.MarkTelegramConversationReadResponse], error) {
	if err := s.inbox.MarkRead(ctx, tenant(ctx), req.Msg.GetConversationId()); err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.MarkTelegramConversationReadResponse{}), nil
}

func (s *telegramService) DownloadTelegramFile(ctx context.Context, req *connect.Request[panmailv1.DownloadTelegramFileRequest]) (*connect.Response[panmailv1.DownloadTelegramFileResponse], error) {
	f, err := s.inbox.Download(ctx, tenant(ctx), req.Msg.GetChatMessageId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.DownloadTelegramFileResponse{
		FileName: f.Name, ContentType: f.ContentType, Content: f.Content,
	}), nil
}
