// Package services exposes push over Connect.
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
	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/usecases"
	"github.com/gsoultan/panmail/internal/responses"
)

type pushService struct {
	providers *usecases.Providers
	pushes    *usecases.Pushes
}

// NewPushService builds the service.
func NewPushService(providers *usecases.Providers, pushes *usecases.Pushes) panmailv1connect.PushServiceHandler {
	return &pushService{providers: providers, pushes: pushes}
}

func mapError(err error) error {
	var inv *usecases.InvalidError
	switch {
	case errors.As(err, &inv):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, usecases.ErrProviderNotFound), errors.Is(err, usecases.ErrMessageNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, usecases.ErrIdempotencyConflict):
		return connect.NewError(connect.CodeAlreadyExists, err)
	case errors.Is(err, usecases.ErrEncryptionUnavailable):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	}
	slog.Error("push: request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("push: internal error"))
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

// --- providers --------------------------------------------------------------

func providerToProto(p *entities.Provider) *panmailv1.PushProvider {
	return &panmailv1.PushProvider{
		Id: p.ID, TenantId: p.TenantID, Name: p.Name,
		ProjectId: p.ProjectID, ClientEmail: p.ClientEmail, KeyId: p.KeyID,
		AndroidPriority:        p.AndroidPriority,
		TtlSeconds:             int32(p.TTLSeconds),
		RateLimitPerSecond:     int32(p.RateLimitPerSecond),
		UnhealthyAfterErrors:   int32(p.UnhealthyAfterErrors),
		UnhealthyWindowSeconds: int32(p.UnhealthyWindowSeconds),
		Health:                 panmailv1.PushProviderHealth(p.Health),
		HealthSince:            ts(p.HealthSince),
		HealthNote:             p.HealthNote,
		CreatedAt:              ts(p.CreatedAt),
		UpdatedAt:              ts(p.UpdatedAt),
	}
}

func providerFromProto(in *panmailv1.PushProvider) *entities.Provider {
	return &entities.Provider{
		ID: in.GetId(), Name: in.GetName(), ServiceAccountJSON: in.GetServiceAccountJson(),
		AndroidPriority:        in.GetAndroidPriority(),
		TTLSeconds:             int(in.GetTtlSeconds()),
		RateLimitPerSecond:     int(in.GetRateLimitPerSecond()),
		UnhealthyAfterErrors:   int(in.GetUnhealthyAfterErrors()),
		UnhealthyWindowSeconds: int(in.GetUnhealthyWindowSeconds()),
	}
}

func (s *pushService) ListPushProviders(ctx context.Context, _ *connect.Request[panmailv1.ListPushProvidersRequest]) (*connect.Response[panmailv1.ListPushProvidersResponse], error) {
	list, err := s.providers.List(ctx, authmiddlewares.GetTenantID(ctx))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.PushProvider, len(list))
	for i, p := range list {
		out[i] = providerToProto(p)
	}
	return connect.NewResponse(&panmailv1.ListPushProvidersResponse{Providers: out}), nil
}

func (s *pushService) GetPushProvider(ctx context.Context, req *connect.Request[panmailv1.GetPushProviderRequest]) (*connect.Response[panmailv1.GetPushProviderResponse], error) {
	p, err := s.providers.Get(ctx, authmiddlewares.GetTenantID(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.GetPushProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *pushService) CreatePushProvider(ctx context.Context, req *connect.Request[panmailv1.CreatePushProviderRequest]) (*connect.Response[panmailv1.CreatePushProviderResponse], error) {
	in := req.Msg.GetProvider()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider is required"))
	}
	tenantID := authmiddlewares.GetTenantID(ctx)
	p, err := s.providers.Create(ctx, tenantID, providerFromProto(in))
	if err != nil {
		return nil, mapError(err)
	}
	slog.Info("push provider created", "tenant_id", tenantID, "provider_id", p.ID, "project_id", p.ProjectID)
	return connect.NewResponse(&panmailv1.CreatePushProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *pushService) UpdatePushProvider(ctx context.Context, req *connect.Request[panmailv1.UpdatePushProviderRequest]) (*connect.Response[panmailv1.UpdatePushProviderResponse], error) {
	in := req.Msg.GetProvider()
	if in == nil || in.GetId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider with an id is required"))
	}
	tenantID := authmiddlewares.GetTenantID(ctx)
	p, err := s.providers.Update(ctx, tenantID, providerFromProto(in))
	if err != nil {
		return nil, mapError(err)
	}
	slog.Info("push provider updated", "tenant_id", tenantID, "provider_id", p.ID,
		"credentials_replaced", in.GetServiceAccountJson() != "")
	return connect.NewResponse(&panmailv1.UpdatePushProviderResponse{Provider: providerToProto(p)}), nil
}

func (s *pushService) DeletePushProvider(ctx context.Context, req *connect.Request[panmailv1.DeletePushProviderRequest]) (*connect.Response[panmailv1.DeletePushProviderResponse], error) {
	tenantID := authmiddlewares.GetTenantID(ctx)
	if err := s.providers.Delete(ctx, tenantID, req.Msg.GetId()); err != nil {
		return nil, mapError(err)
	}
	slog.Info("push provider deleted", "tenant_id", tenantID, "provider_id", req.Msg.GetId())
	return connect.NewResponse(&panmailv1.DeletePushProviderResponse{}), nil
}

func (s *pushService) VerifyPushProvider(ctx context.Context, req *connect.Request[panmailv1.VerifyPushProviderRequest]) (*connect.Response[panmailv1.VerifyPushProviderResponse], error) {
	var draft *entities.Provider
	if in := req.Msg.GetProvider(); in != nil {
		draft = providerFromProto(in)
	}
	r, err := s.providers.Verify(ctx, authmiddlewares.GetTenantID(ctx), req.Msg.GetId(), draft)
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.VerifyPushProviderResponse{
		Ok: r.OK, Message: r.Message, LatencyMs: r.Latency.Milliseconds(),
	}), nil
}

// --- sending ----------------------------------------------------------------

func sendInput(in *panmailv1.SendPushRequest) *usecases.SendInput {
	devices := make([]usecases.Device, len(in.GetDevices()))
	for i, d := range in.GetDevices() {
		devices[i] = usecases.Device{Token: d.GetToken(), Platform: entities.Platform(d.GetPlatform())}
	}
	atts := make([]fcm.Attachment, len(in.GetAttachments()))
	for i, a := range in.GetAttachments() {
		atts[i] = fcm.Attachment{Name: a.GetName(), URL: a.GetUrl(), MimeType: a.GetMimeType(), Size: a.GetSizeBytes()}
	}
	return &usecases.SendInput{
		ProviderID: in.GetProviderId(), IdempotencyKey: in.GetIdempotencyKey(), RecipientID: in.GetRecipientId(),
		Devices: devices, Topic: in.GetTopic(), Condition: in.GetCondition(),
		Content: fcm.Content{
			Title: in.GetTitle(), Body: in.GetBody(), ImageURL: in.GetImageUrl(),
			Sound: in.GetSound(), ChannelID: in.GetAndroidChannelId(),
			Data: in.GetData(), Attachments: atts, CollapseKey: in.GetCollapseKey(),
			TTLSeconds: int(in.GetTtlSeconds()), AndroidPriority: in.GetAndroidPriority(),
		},
		Metadata: in.GetMetadata(),
	}
}

func deliveryToProto(d *entities.Delivery) *panmailv1.PushDelivery {
	out := &panmailv1.PushDelivery{
		Id: d.ID, MessageId: d.MessageID, ProviderId: d.ProviderID,
		TargetKind:          panmailv1.PushTargetKind(d.TargetKind),
		TargetDisplay:       d.TargetDisplay,
		Platform:            panmailv1.PushPlatform(d.Platform),
		RecipientId:         d.RecipientID,
		Outcome:             panmailv1.PushOutcome(d.Outcome),
		Attempts:            int32(d.Attempts),
		HttpStatus:          int32(d.HTTPStatus),
		FcmMessageId:        d.FCMMessageID,
		SkippedKnownInvalid: d.SkippedKnownInvalid,
		CreatedAt:           ts(d.CreatedAt),
		UpdatedAt:           ts(d.UpdatedAt),
	}
	if d.Outcome == entities.OutcomeQueued || d.Outcome == entities.OutcomeRetrying {
		out.NextAttemptAt = ts(d.NextAttemptAt)
	}
	if d.ErrorCode != entities.CodeNone {
		out.ErrorCode = d.ErrorCode.Name()
		out.ErrorMessage = d.ErrorText
		if out.ErrorMessage == "" {
			out.ErrorMessage = d.ErrorCode.Text()
		}
	}
	return out
}

func deliveriesToProto(ds []*entities.Delivery) []*panmailv1.PushDelivery {
	out := make([]*panmailv1.PushDelivery, len(ds))
	for i, d := range ds {
		out[i] = deliveryToProto(d)
	}
	return out
}

func (s *pushService) SendPush(ctx context.Context, req *connect.Request[panmailv1.SendPushRequest]) (*connect.Response[panmailv1.SendPushResponse], error) {
	r, err := s.pushes.Send(ctx, authmiddlewares.GetTenantID(ctx), sendInput(req.Msg))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.SendPushResponse{
		MessageId: r.Message.ID, Deliveries: deliveriesToProto(r.Deliveries), Duplicate: r.Duplicate,
	}), nil
}

func (s *pushService) ValidatePush(ctx context.Context, req *connect.Request[panmailv1.ValidatePushRequest]) (*connect.Response[panmailv1.ValidatePushResponse], error) {
	in := req.Msg.GetPush()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("push is required"))
	}
	ds, err := s.pushes.Validate(ctx, authmiddlewares.GetTenantID(ctx), sendInput(in))
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ValidatePushResponse{Deliveries: deliveriesToProto(ds)}), nil
}

// --- reporting --------------------------------------------------------------

func (s *pushService) GetPushMessage(ctx context.Context, req *connect.Request[panmailv1.GetPushMessageRequest]) (*connect.Response[panmailv1.GetPushMessageResponse], error) {
	m, ds, err := s.pushes.Message(ctx, authmiddlewares.GetTenantID(ctx), req.Msg.GetId())
	if err != nil {
		return nil, mapError(err)
	}
	deliveries := deliveriesToProto(ds)
	rs := s.pushes.Responses(ctx, authmiddlewares.GetTenantID(ctx), m.ID)
	for _, d := range deliveries {
		d.Responses = responses.Of(rs, d.Id)
	}
	return connect.NewResponse(&panmailv1.GetPushMessageResponse{Message: &panmailv1.PushMessage{
		Id: m.ID, ProviderId: m.ProviderID, IdempotencyKey: m.IdempotencyKey, RecipientId: m.RecipientID,
		TargetKind: panmailv1.PushTargetKind(m.TargetKind), PayloadJson: string(m.Payload),
		Metadata: m.Metadata, CreatedAt: ts(m.CreatedAt), Deliveries: deliveries,
	}}), nil
}

func (s *pushService) ListPushDeliveries(ctx context.Context, req *connect.Request[panmailv1.ListPushDeliveriesRequest]) (*connect.Response[panmailv1.ListPushDeliveriesResponse], error) {
	m := req.Msg
	f := entities.Filter{
		From: fromTS(m.GetFrom()), To: fromTS(m.GetTo()),
		ProviderIDs: m.GetProviderIds(), PageSize: int(m.GetPageSize()),
	}
	for _, o := range m.GetOutcomes() {
		f.Outcomes = append(f.Outcomes, entities.Outcome(o))
	}
	for _, p := range m.GetPlatforms() {
		f.Platforms = append(f.Platforms, entities.Platform(p))
	}
	for _, name := range m.GetErrorCodes() {
		codes := entities.CodesNamed(name)
		if len(codes) == 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown error code "+name))
		}
		f.ErrorCodes = append(f.ErrorCodes, codes...)
	}
	ds, next, err := s.pushes.Deliveries(ctx, authmiddlewares.GetTenantID(ctx), usecases.ListQuery{
		Filter: f, Query: m.GetQuery(), PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ListPushDeliveriesResponse{
		Deliveries: deliveriesToProto(ds), NextPageToken: next,
	}), nil
}

func (s *pushService) GetPushReport(ctx context.Context, req *connect.Request[panmailv1.GetPushReportRequest]) (*connect.Response[panmailv1.GetPushReportResponse], error) {
	r, err := s.pushes.Report(ctx, authmiddlewares.GetTenantID(ctx),
		fromTS(req.Msg.GetFrom()), fromTS(req.Msg.GetTo()), req.Msg.GetProviderIds())
	if err != nil {
		return nil, mapError(err)
	}
	out := &panmailv1.PushReport{
		Attempts: r.Attempts, Accepted: r.Accepted, InvalidTokens: r.InvalidTokens,
		Failed: r.Failed, Retrying: r.Retrying, QueuedNow: r.QueuedNow,
	}
	for _, d := range r.Days {
		out.Days = append(out.Days, &panmailv1.PushReportDay{
			Day: d.Day, Accepted: d.Accepted, InvalidTokens: d.InvalidTokens, Failed: d.Failed, Retrying: d.Retrying,
		})
	}
	for _, e := range r.Errors {
		out.Errors = append(out.Errors, &panmailv1.PushErrorBucket{
			ErrorCode: e.Code.Name(), Blame: string(e.Code.Blame()), Count: e.Count,
		})
	}
	return connect.NewResponse(&panmailv1.GetPushReportResponse{Report: out}), nil
}

func (s *pushService) ListInvalidPushTokens(ctx context.Context, req *connect.Request[panmailv1.ListInvalidPushTokensRequest]) (*connect.Response[panmailv1.ListInvalidPushTokensResponse], error) {
	list, next, err := s.pushes.InvalidTokens(ctx, authmiddlewares.GetTenantID(ctx),
		int(req.Msg.GetPageSize()), req.Msg.GetPageToken())
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]*panmailv1.InvalidPushToken, len(list))
	for i, t := range list {
		out[i] = &panmailv1.InvalidPushToken{
			TokenHash: hexHash(t.TokenHash), Reason: t.Reason.Name(), ProviderId: t.ProviderID,
			FirstSeen: ts(t.FirstSeen), ExpiresAt: ts(t.ExpiresAt),
		}
	}
	return connect.NewResponse(&panmailv1.ListInvalidPushTokensResponse{Tokens: out, NextPageToken: next}), nil
}

func (s *pushService) ClearInvalidPushToken(ctx context.Context, req *connect.Request[panmailv1.ClearInvalidPushTokenRequest]) (*connect.Response[panmailv1.ClearInvalidPushTokenResponse], error) {
	ok, err := s.pushes.ClearInvalidToken(ctx, authmiddlewares.GetTenantID(ctx), req.Msg.GetToken(), req.Msg.GetTokenHash())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.ClearInvalidPushTokenResponse{Cleared: ok}), nil
}

func (s *pushService) RetryPushDeliveries(ctx context.Context, req *connect.Request[panmailv1.RetryPushDeliveriesRequest]) (*connect.Response[panmailv1.RetryPushDeliveriesResponse], error) {
	n, err := s.pushes.Retry(ctx, authmiddlewares.GetTenantID(ctx), req.Msg.GetDeliveryIds())
	if err != nil {
		return nil, mapError(err)
	}
	return connect.NewResponse(&panmailv1.RetryPushDeliveriesResponse{Queued: int32(n)}), nil
}

const hexDigits = "0123456789abcdef"

func hexHash(h [16]byte) string {
	var b [32]byte
	for i, c := range h {
		b[i*2], b[i*2+1] = hexDigits[c>>4], hexDigits[c&0xf]
	}
	return string(b[:])
}
