package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/gsmail"
	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	providerEntities "github.com/gsoultan/panmail/internal/email_provider/repositories/entities"
	evententities "github.com/gsoultan/panmail/internal/event/repositories/entities"
	eventstores "github.com/gsoultan/panmail/internal/event/repositories/stores"
	eventusecases "github.com/gsoultan/panmail/internal/event/usecases"
	suppressionentities "github.com/gsoultan/panmail/internal/suppression/repositories/entities"
	templateentities "github.com/gsoultan/panmail/internal/template/repositories/entities"
	"github.com/gsoultan/panmail/pkg/tracking"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	testTenantID    = "00000000-0000-0000-0000-000000000001"
	testProviderID  = "00000000-0000-0000-0000-000000000002"
	testTemplateID  = "00000000-0000-0000-0000-000000000003"
	testTemplate2ID = "00000000-0000-0000-0000-000000000004"
)

type mockProviderRepo struct {
	provider *providerEntities.EmailProvider
}

func (m *mockProviderRepo) Create(ctx context.Context, p *providerEntities.EmailProvider) error {
	return nil
}
func (m *mockProviderRepo) GetByID(ctx context.Context, tenantID, id string) (*providerEntities.EmailProvider, error) {
	return m.provider, nil
}
func (m *mockProviderRepo) List(ctx context.Context, tenantID string, name string, providerType string, pageSize int, pageToken string) ([]*providerEntities.EmailProvider, string, error) {
	if m.provider != nil {
		return []*providerEntities.EmailProvider{m.provider}, "", nil
	}
	return nil, "", nil
}
func (m *mockProviderRepo) Update(ctx context.Context, p *providerEntities.EmailProvider) error {
	return nil
}
func (m *mockProviderRepo) Delete(ctx context.Context, tenantID, id string) error { return nil }

type mockOutboxRepo struct {
	emails []*entities.OutboxEmail
}

func (m *mockOutboxRepo) Create(ctx context.Context, e *entities.OutboxEmail) error {
	m.emails = append(m.emails, e)
	return nil
}
func (m *mockOutboxRepo) GetByID(ctx context.Context, id string) (*entities.OutboxEmail, error) {
	return nil, nil
}
func (m *mockOutboxRepo) ListPending(ctx context.Context, limit int) ([]*entities.OutboxEmail, error) {
	return nil, nil
}
func (m *mockOutboxRepo) Update(ctx context.Context, e *entities.OutboxEmail) error { return nil }
func (m *mockOutboxRepo) Delete(ctx context.Context, id string) error               { return nil }
func (m *mockOutboxRepo) CountPending(ctx context.Context, tenantID string) (int64, error) {
	return int64(len(m.emails)), nil
}

type mockEventRepo struct {
	events []*evententities.EmailEvent
}

func (m *mockEventRepo) Write(ctx context.Context, e *evententities.EmailEvent) error {
	m.events = append(m.events, e)
	return nil
}
func (m *mockEventRepo) List(ctx context.Context, tenantID string, filter eventstores.ListFilter) ([]*evententities.EmailEvent, string, error) {
	return nil, "", nil
}
func (m *mockEventRepo) GetByID(ctx context.Context, tenantID, id string) (*evententities.EmailEvent, error) {
	return nil, nil
}
func (m *mockEventRepo) GetMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time) (map[string]int64, error) {
	return nil, nil
}
func (m *mockEventRepo) GetTimeSeriesMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time, granularity string) (map[string]map[string]int64, error) {
	return nil, nil
}

func (m *mockEventRepo) WriteMessage(ctx context.Context, message *evententities.EmailMessage) error {
	return nil
}

func (m *mockEventRepo) GetMessage(ctx context.Context, tenantID string, messageID string) (*evententities.EmailMessage, error) {
	return nil, nil
}

func (m *mockEventRepo) GetLatestMessageForRecipient(ctx context.Context, tenantID string, recipient string) (*evententities.EmailMessage, error) {
	return nil, nil
}

func (m *mockEventRepo) TruncateBefore(ctx context.Context, before time.Time) (int64, error) {
	return 0, nil
}

func (m *mockEventRepo) TruncateMessagesBefore(ctx context.Context, before time.Time) (int64, error) {
	return 0, nil
}

func (m *mockEventRepo) PruneArchivesBefore(ctx context.Context, before time.Time) (int64, error) {
	return 0, nil
}

func (m *mockEventRepo) ListArchives(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]evententities.ArchiveInfo, string, error) {
	return nil, "", nil
}

func (m *mockEventRepo) GetArchive(ctx context.Context, tenantID, id string) ([]byte, string, error) {
	return nil, "", nil
}

func (m *mockEventRepo) WriteResourceMetric(ctx context.Context, cpuUsage float64, memUsage uint64, load15 float64) error {
	return nil
}

func (m *mockEventRepo) GetResourceHistory(ctx context.Context, since time.Time) ([]evententities.ResourcePoint, error) {
	return nil, nil
}

func (m *mockEventRepo) Close() error { return nil }

type mockEventUsecase struct {
	events   []*evententities.EmailEvent
	messages []*panmailv1.EmailMessage
	// listErr, when set, is what ListByMessageID answers: the delivery
	// history could not be read.
	listErr error
}

func (m *mockEventUsecase) RecordEvent(ctx context.Context, tenantID, providerID, messageID string, eventType panmailv1.EmailEventType, recipient string, subject string, errorMessage string, metadata map[string]any) error {
	m.events = append(m.events, &evententities.EmailEvent{
		TenantID:     tenantID,
		ProviderID:   providerID,
		MessageID:    messageID,
		Type:         eventType,
		Recipient:    recipient,
		Subject:      subject,
		Metadata:     metadata,
		ErrorMessage: errorMessage,
		Timestamp:    time.Now(),
	})
	return nil
}
func (m *mockEventUsecase) ListEvents(ctx context.Context, tenantID string, filter eventusecases.ListFilter) ([]*panmailv1.EmailEvent, string, error) {
	return nil, "", nil
}
func (m *mockEventUsecase) GetMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time) (map[string]int64, []*panmailv1.MetricInfo, error) {
	return nil, nil, nil
}
func (m *mockEventUsecase) GetTimeSeriesMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time, granularity string) (map[string]map[string]int64, error) {
	return nil, nil
}
func (m *mockEventUsecase) GetEvent(ctx context.Context, tenantID string, id string, omitMessage bool) (*panmailv1.EmailEvent, *panmailv1.EmailMessage, error) {
	return nil, nil, nil
}
func (m *mockEventUsecase) ListByMessageID(ctx context.Context, tenantID string, messageID string) ([]*panmailv1.EmailEvent, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	var res []*panmailv1.EmailEvent
	for _, e := range m.events {
		if e.MessageID == messageID {
			meta, _ := structpb.NewStruct(e.Metadata)
			res = append(res, &panmailv1.EmailEvent{
				Id:           e.ID,
				TenantId:     e.TenantID,
				ProviderId:   e.ProviderID,
				MessageId:    e.MessageID,
				Type:         e.Type,
				Recipient:    e.Recipient,
				Timestamp:    timestamppb.New(e.Timestamp),
				Metadata:     meta,
				ErrorMessage: e.ErrorMessage,
			})
		}
	}
	return res, nil
}
func (m *mockEventUsecase) SaveMessage(ctx context.Context, message *panmailv1.EmailMessage) error {
	m.messages = append(m.messages, message)
	return nil
}
func (m *mockEventUsecase) StartCleanupTask(ctx context.Context, interval time.Duration, retentionDays int) {
}
func (m *mockEventUsecase) GetPerformanceMetrics(ctx context.Context) (eventusecases.PerformanceMetrics, error) {
	return eventusecases.PerformanceMetrics{}, nil
}
func (m *mockEventUsecase) ListArchives(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]evententities.ArchiveInfo, string, error) {
	return nil, "", nil
}
func (m *mockEventUsecase) SetRedactionSource(eventusecases.RedactionSource) {}
func (m *mockEventUsecase) SetSuppressor(eventusecases.Suppressor)           {}

func (m *mockEventUsecase) GetArchive(ctx context.Context, tenantID, id string) ([]byte, string, error) {
	return nil, "", nil
}

type mockTemplateRepo struct {
	template *templateentities.Template
}

func (m *mockTemplateRepo) Create(ctx context.Context, t *templateentities.Template) error {
	return nil
}
func (m *mockTemplateRepo) GetByID(ctx context.Context, tenantID, id string) (*templateentities.Template, error) {
	return m.template, nil
}
func (m *mockTemplateRepo) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*templateentities.Template, string, error) {
	return nil, "", nil
}
func (m *mockTemplateRepo) Update(ctx context.Context, t *templateentities.Template) error {
	return nil
}
func (m *mockTemplateRepo) Delete(ctx context.Context, tenantID, id string) error { return nil }

type mockSuppressionRepo struct {
	suppression *suppressionentities.Suppression
}

func (m *mockSuppressionRepo) CreateMany(context.Context, []*suppressionentities.Suppression) (int, error) {
	return 0, nil
}

func (m *mockSuppressionRepo) Create(ctx context.Context, s *suppressionentities.Suppression) error {
	return nil
}
func (m *mockSuppressionRepo) Delete(ctx context.Context, tenantID, email string) error { return nil }
func (m *mockSuppressionRepo) GetByEmail(ctx context.Context, tenantID, email string) (*suppressionentities.Suppression, error) {
	return m.suppression, nil
}
func (m *mockSuppressionRepo) GetByEmails(ctx context.Context, tenantID string, emails []string) (map[string]*suppressionentities.Suppression, error) {
	found := make(map[string]*suppressionentities.Suppression, len(emails))
	if m.suppression == nil {
		return found, nil
	}
	// The single fixture stands in for every address, which is what the
	// per-address mock did before.
	for _, email := range emails {
		found[strings.ToLower(strings.TrimSpace(email))] = m.suppression
	}
	return found, nil
}
func (m *mockSuppressionRepo) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*suppressionentities.Suppression, string, error) {
	return nil, "", nil
}

type mockFactory struct {
	sender gsmail.Sender
	err    error
}

func (m *mockFactory) CreateSender(p *providerEntities.EmailProvider) (gsmail.Sender, error) {
	return m.sender, m.err
}
func (m *mockFactory) CreateReceiver(p *providerEntities.EmailProvider) (gsmail.Receiver, error) {
	return nil, nil
}
func (m *mockFactory) Close() error { return nil }

type mockSender struct {
	err        error
	sentEmails []gsmail.Email
}

func (m *mockSender) Send(ctx context.Context, email gsmail.Email) error {
	m.sentEmails = append(m.sentEmails, email)
	return m.err
}
func (m *mockSender) Validate(ctx context.Context, email string) error { return nil }
func (m *mockSender) Ping(ctx context.Context) error                   { return nil }
func (m *mockSender) SetRetryConfig(config gsmail.RetryConfig)         {}

func TestSendEmailUsecase_SendEmail(t *testing.T) {
	tests := []struct {
		name     string
		provider *providerEntities.EmailProvider
		template *templateentities.Template
		sender   *mockSender
		req      *panmailv1.SendEmailRequest
		wantSub  string
		wantHTML string
		wantErr  bool
	}{
		{
			name: "Successful Send",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
			},
			sender: &mockSender{},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "from@example.com",
				To:         []string{"to@example.com"},
				Subject:    "Hello",
				Body:       "World",
			},
			wantSub: "Hello",
			wantErr: false,
		},
		{
			name: "Templated Send",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
			},
			sender: &mockSender{},
			template: &templateentities.Template{
				ID:       testTemplateID,
				Subject:  "Hello {{name}}",
				BodyHTML: "<p>Welcome to {{product}}</p>",
			},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "from@example.com",
				To:         []string{"to@example.com"},
				TemplateId: testTemplateID,
				TemplateData: func() *structpb.Struct {
					s, _ := structpb.NewStruct(map[string]any{"name": "Junie", "product": "Panmail"})
					return s
				}(),
			},
			wantSub:  "Hello Junie",
			wantHTML: "<p>Welcome to Panmail</p>",
			wantErr:  false,
		},
		{
			name: "Go-style Template Variables",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
			},
			sender: &mockSender{},
			template: &templateentities.Template{
				ID:       testTemplate2ID,
				Subject:  "Hello {{.name}}",
				BodyHTML: "<p>Welcome to {{.product}}</p>",
			},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "from@example.com",
				To:         []string{"to@example.com"},
				TemplateId: testTemplate2ID,
				TemplateData: func() *structpb.Struct {
					s, _ := structpb.NewStruct(map[string]any{"name": "Junie", "product": "Panmail"})
					return s
				}(),
			},
			wantSub:  "Hello Junie",
			wantHTML: "<p>Welcome to Panmail</p>",
			wantErr:  false,
		},
		{
			name:     "Provider Not Found",
			provider: nil,
			sender:   &mockSender{},
			req: &panmailv1.SendEmailRequest{
				ProviderId: "invalid",
			},
			wantErr: true,
		},
		{
			name: "Send Error",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
			},
			sender: &mockSender{err: errors.New("smtp error")},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "from@example.com",
				To:         []string{"to@example.com"},
			},
			wantErr: false, // Now returns res with PENDING status, not error
		},
		{
			// Once asserted the opposite. A From domain that differs from the
			// SMTP host is how every hosted ESP works, and rejecting it made
			// Panmail unusable with SendGrid, SES, Mailgun and Postmark. The
			// control that decides who may send is the provider's
			// allowed senders list, covered in send_email_domain_test.go.
			name: "Sender domain need not match the provider host",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
				Config: func() []byte {
					c := &panmailv1.SmtpConfig{Host: "smtp.example.com"}
					b, _ := json.Marshal(c)
					return b
				}(),
			},
			sender: &mockSender{},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "user@wrongdomain.com",
				To:         []string{"to@example.com"},
				Subject:    "Hello",
				Body:       "World",
			},
			wantErr: false,
		},
		{
			name: "Domain Match",
			provider: &providerEntities.EmailProvider{
				ID:   testProviderID,
				Name: "SMTP Provider",
				Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
				Config: func() []byte {
					c := &panmailv1.SmtpConfig{Host: "smtp.example.com"}
					b, _ := json.Marshal(c)
					return b
				}(),
			},
			sender: &mockSender{},
			req: &panmailv1.SendEmailRequest{
				ProviderId: testProviderID,
				From:       "user@example.com",
				To:         []string{"to@example.com"},
				Subject:    "Hello",
				Body:       "World",
			},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockProviderRepo{provider: tc.provider}
			templateRepo := &mockTemplateRepo{template: tc.template}
			suppressionRepo := &mockSuppressionRepo{}
			eventUsecase := &mockEventUsecase{}
			outboxRepo := &mockOutboxRepo{}
			factory := &mockFactory{sender: tc.sender}
			renderer := NewTemplateRenderer()
			u := NewSendEmailUsecase(SendEmailDeps{
				ProviderRepo:    repo,
				TemplateRepo:    templateRepo,
				SuppressionRepo: suppressionRepo,
				OutboxRepo:      outboxRepo,
				EventUsecase:    eventUsecase,
				ProviderFactory: factory,
				Renderer:        renderer,
				BaseURL:         "http://localhost",
				TrackingSigner:  tracking.NewSigner([]byte("test-tracking-key")),
			})

			res, err := u.SendEmail(context.Background(), testTenantID, tc.req)
			if (err != nil) != tc.wantErr {
				t.Fatalf("SendEmail() error = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && !tc.wantErr {
				if len(outboxRepo.emails) == 0 {
					t.Error("expected email to be queued in outbox")
				} else {
					if res.Status != panmailv1.EmailEventType_EMAIL_EVENT_TYPE_PENDING {
						t.Errorf("expected status PENDING, got %v", res.Status)
					}
				}
			}
			if err == nil && tc.wantSub != "" {
				if len(eventUsecase.messages) == 0 {
					t.Fatalf("expected message to be saved")
				}
				msg := eventUsecase.messages[0]
				if msg.Subject != tc.wantSub {
					t.Errorf("expected subject %q, got %q", tc.wantSub, msg.Subject)
				}
				if tc.wantHTML != "" && msg.BodyHtml != tc.wantHTML {
					// Note: injectTracking might add pixels, so we check for containment if needed
					// But in this mock tracking might be disabled if baseURL is empty or not matching.
					// In NewSendEmailUsecase above we pass "http://localhost".
					if !strings.Contains(msg.BodyHtml, tc.wantHTML) {
						t.Errorf("expected HTML to contain %q, got %q", tc.wantHTML, msg.BodyHtml)
					}
				}
			}
		})
	}
}

func TestSendEmailUsecase_doSend_MultiRecipient(t *testing.T) {
	provider := &providerEntities.EmailProvider{
		ID: testProviderID, Name: "SMTP", Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
	}
	repo := &mockProviderRepo{provider: provider}
	sender := &mockSender{}
	eventUsecase := &mockEventUsecase{}
	factory := &mockFactory{sender: sender}
	u := NewSendEmailUsecase(SendEmailDeps{
		ProviderRepo:    repo,
		EventUsecase:    eventUsecase,
		ProviderFactory: factory,
		Renderer:        NewTemplateRenderer(),
		BaseURL:         "http://localhost",
		TrackingSigner:  tracking.NewSigner([]byte("test-tracking-key")),
	})

	req := &panmailv1.SendEmailRequest{
		ProviderId: testProviderID,
		From:       "from@example.com",
		To:         []string{"a@example.com", "b@example.com"},
		Subject:    "Hello",
		BodyHtml:   "<html><body><a href=\"https://google.com\">Click me</a></body></html>",
	}

	ctx := context.WithValue(context.Background(), SkipOutboxKey, true)
	_, err := u.SendEmail(ctx, testTenantID, req)
	if err != nil {
		t.Fatalf("doSend failed: %v", err)
	}

	// Verify we sent 2 separate emails
	if len(sender.sentEmails) != 2 {
		t.Errorf("expected 2 sent emails, got %d", len(sender.sentEmails))
	}

	// Verify events: each recipient should have SENT and DELIVERED
	sentA, deliveredA, sentB, deliveredB := false, false, false, false
	for _, e := range eventUsecase.events {
		if e.Recipient == "a@example.com" {
			if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT {
				sentA = true
			}
			if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED {
				deliveredA = true
			}
		}
		if e.Recipient == "b@example.com" {
			if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT {
				sentB = true
			}
			if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED {
				deliveredB = true
			}
		}
	}

	if !sentA || !deliveredA || !sentB || !deliveredB {
		t.Errorf("missing events for recipients. A: sent=%v, deliv=%v; B: sent=%v, deliv=%v", sentA, deliveredA, sentB, deliveredB)
	}

	// Verify tracking URLs are unique per recipient
	urlA := ""
	urlB := ""
	for _, email := range sender.sentEmails {
		body := string(email.HTMLBody)
		// Envelope, not To: every copy now carries the full visible To and Cc
		// in its headers, and the envelope is what names the one address this
		// copy is delivered to.
		if strings.Contains(envelopeOf(email), "a@example.com") {
			urlA = body
		} else if strings.Contains(envelopeOf(email), "b@example.com") {
			urlB = body
		}
	}

	if urlA == urlB {
		t.Error("tracking URLs should be unique for each recipient")
	}

	recipientAEncoded := base64.RawURLEncoding.EncodeToString([]byte("a@example.com"))
	recipientBEncoded := base64.RawURLEncoding.EncodeToString([]byte("b@example.com"))

	if !strings.Contains(urlA, recipientAEncoded) {
		t.Errorf("urlA missing recipient encoding: %s", urlA)
	}
	if !strings.Contains(urlB, recipientBEncoded) {
		t.Errorf("urlB missing recipient encoding: %s", urlB)
	}
}

func TestSendEmailUsecase_MultiRecipient_PartialFailure(t *testing.T) {
	provider := &providerEntities.EmailProvider{
		ID: testProviderID, Name: "SMTP", Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
	}
	repo := &mockProviderRepo{provider: provider}

	// Sender that fails for a specific recipient
	sender := &mockSenderFunc{
		sendFn: func(email gsmail.Email) error {
			if envelopeOf(email) == "fail@example.com" {
				return errors.New("delivery failed")
			}
			return nil
		},
	}

	eventUsecase := &mockEventUsecase{}
	factory := &mockFactory{sender: sender}
	u := NewSendEmailUsecase(SendEmailDeps{
		ProviderRepo:    repo,
		EventUsecase:    eventUsecase,
		ProviderFactory: factory,
		Renderer:        NewTemplateRenderer(),
		BaseURL:         "http://localhost",
		TrackingSigner:  tracking.NewSigner([]byte("test-tracking-key")),
	})

	req := &panmailv1.SendEmailRequest{
		ProviderId: testProviderID,
		From:       "from@example.com",
		To:         []string{"success@example.com", "fail@example.com", "another-success@example.com"},
		Subject:    "Partial Failure Test",
		Body:       "Hello",
	}

	ctx := context.WithValue(context.Background(), SkipOutboxKey, true)
	_, err := u.SendEmail(ctx, testTenantID, req)

	// The pass still delivers to everyone it can -- the assertions below check
	// that -- but it no longer reports success. It used to, because some
	// recipients succeeded, and the worker then deleted the row with
	// fail@example.com still on it: a transient failure that was never tried
	// again, while its last event promised it would be. It now reports the
	// failure for that recipient alone, retryable, so the row stays for it.
	var perRecipient *RecipientFailuresError
	if !errors.As(err, &perRecipient) {
		t.Fatalf("error = %v, want a RecipientFailuresError for the recipient that failed", err)
	}
	if perRecipient.Delivered != 2 {
		t.Errorf("delivered = %d, want the two that succeeded", perRecipient.Delivered)
	}
	if retry := perRecipient.Retryable(); len(retry) != 1 || retry[0].Recipient != "fail@example.com" {
		t.Errorf("retryable = %+v, want only fail@example.com", retry)
	}

	// Verify events
	delivered := make(map[string]bool)
	deferred := make(map[string]bool)
	for _, e := range eventUsecase.events {
		if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED {
			delivered[e.Recipient] = true
		}
		if e.Type == panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DEFERRED {
			deferred[e.Recipient] = true
		}
	}

	if !delivered["success@example.com"] {
		t.Error("success@example.com should be delivered")
	}
	if !delivered["another-success@example.com"] {
		t.Error("another-success@example.com should be delivered")
	}
	if delivered["fail@example.com"] {
		t.Error("fail@example.com should NOT be delivered")
	}
	if !deferred["fail@example.com"] {
		t.Error("fail@example.com should be deferred")
	}
}

type mockSenderFunc struct {
	sendFn func(email gsmail.Email) error
}

func (m *mockSenderFunc) Send(ctx context.Context, email gsmail.Email) error {
	return m.sendFn(email)
}
func (m *mockSenderFunc) Validate(ctx context.Context, email string) error { return nil }
func (m *mockSenderFunc) Ping(ctx context.Context) error                   { return nil }
func (m *mockSenderFunc) SetRetryConfig(config gsmail.RetryConfig)         {}

func (m *mockOutboxRepo) RenewClaim(context.Context, string, string, time.Time) (bool, error) {
	return true, nil
}

func (m *mockOutboxRepo) ClaimPending(ctx context.Context, limit int, leaseFor time.Duration) ([]*entities.OutboxEmail, error) {
	return m.ListPending(ctx, limit)
}

// envelopeOf returns the single address a copy is delivered to.
//
// Each recipient gets its own copy so tracking stays personal, while the To and
// Cc headers describe the whole visible audience — so the headers no longer
// identify who a given copy is for. See gsmail.Email.Envelope.
func envelopeOf(email gsmail.Email) string {
	if len(email.Envelope) > 0 {
		return email.Envelope[0]
	}
	if len(email.To) > 0 {
		return email.To[0]
	}
	return ""
}

func (m *mockOutboxRepo) PruneTerminal(ctx context.Context, olderThan time.Time) (int64, error) {
	var removed int64
	kept := m.emails[:0]
	for _, e := range m.emails {
		if e.Status == entities.OutboxStatusFailed && e.UpdatedAt.Before(olderThan) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	m.emails = kept
	return removed, nil
}

func (m *mockOutboxRepo) PruneHeld(context.Context, time.Time) (int64, error) { return 0, nil }

// Keys are not remembered here; the idempotency tests use the real store.
func (m *mockOutboxRepo) CreateWithIdempotencyKey(ctx context.Context, e *entities.OutboxEmail, _ *entities.IdempotencyKey, _ time.Time) error {
	return m.Create(ctx, e)
}
func (m *mockOutboxRepo) GetIdempotencyKey(context.Context, string, string, time.Time) (*entities.IdempotencyKey, error) {
	return nil, nil
}
func (m *mockOutboxRepo) PruneIdempotencyKeys(context.Context, time.Time) (int64, error) {
	return 0, nil
}

func (m *mockOutboxRepo) Stats(context.Context) (int64, time.Time, error) {
	return int64(len(m.emails)), time.Now(), nil
}

// Admission checks every recipient against the suppression list, and it used
// to do that one query at a time — so a hundred-recipient send cost a hundred
// sequential round trips to a database that is usually on another host.
//
// The check is unchanged; its cost is. This pins the shape: the number of
// round trips must not depend on the number of recipients.
func TestSuppressionCostsOneRoundTripWhateverTheRecipientCount(t *testing.T) {
	testCases := []struct {
		name       string
		recipients int
	}{
		{name: "one recipient", recipients: 1},
		{name: "a small list", recipients: 10},
		{name: "a large list", recipients: 250},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			suppressionRepo := &countingSuppressionRepo{}
			usecase := benchUsecase(suppressionRepo)

			recipients := benchRecipients(tc.recipients)
			if _, err := usecase.SendEmail(
				context.Background(), testTenantID, benchRequest(recipients),
			); err != nil {
				t.Fatalf("SendEmail() error = %v", err)
			}

			if got := suppressionRepo.calls.Load(); got != 1 {
				t.Errorf(
					"%d recipients cost %d suppression round trips, want 1",
					tc.recipients, got,
				)
			}
		})
	}
}

// The batch must not become a way to send to a suppressed address. A recipient
// on the list still refuses the whole message, wherever they appear in it.
func TestASuppressedRecipientStillRefusesTheMessage(t *testing.T) {
	testCases := []struct {
		name string
		req  func(suppressed string) *panmailv1.SendEmailRequest
	}{
		{
			name: "suppressed in To",
			req: func(s string) *panmailv1.SendEmailRequest {
				return &panmailv1.SendEmailRequest{
					ProviderId: testProviderID, From: "from@example.com",
					To: []string{"ok@example.com", s}, Subject: "Hi", BodyText: "hi",
				}
			},
		},
		{
			name: "suppressed in Cc",
			req: func(s string) *panmailv1.SendEmailRequest {
				return &panmailv1.SendEmailRequest{
					ProviderId: testProviderID, From: "from@example.com",
					To: []string{"ok@example.com"}, Cc: []string{s},
					Subject: "Hi", BodyText: "hi",
				}
			},
		},
		{
			name: "suppressed in Bcc",
			req: func(s string) *panmailv1.SendEmailRequest {
				return &panmailv1.SendEmailRequest{
					ProviderId: testProviderID, From: "from@example.com",
					To: []string{"ok@example.com"}, Bcc: []string{s},
					Subject: "Hi", BodyText: "hi",
				}
			},
		},
		{
			name: "suppressed under a different case",
			req: func(s string) *panmailv1.SendEmailRequest {
				return &panmailv1.SendEmailRequest{
					ProviderId: testProviderID, From: "from@example.com",
					To:      []string{"ok@example.com", strings.ToUpper(s)},
					Subject: "Hi", BodyText: "hi",
				}
			},
		},
	}

	const suppressedAddress = "gone@example.com"

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			outboxRepo := &mockOutboxRepo{}
			usecase := NewSendEmailUsecase(SendEmailDeps{
				ProviderRepo: &mockProviderRepo{provider: &providerEntities.EmailProvider{
					ID: testProviderID, Name: "SMTP", Type: panmailv1.ProviderType_PROVIDER_TYPE_SMTP,
				}},
				TemplateRepo: &mockTemplateRepo{},
				SuppressionRepo: &fixedSuppressionRepo{
					suppressed: map[string]string{suppressedAddress: "hard bounce"},
				},
				OutboxRepo:      outboxRepo,
				EventUsecase:    &mockEventUsecase{},
				ProviderFactory: &mockFactory{sender: &mockSender{}},
				Renderer:        NewTemplateRenderer(),
				BaseURL:         "http://localhost",
				TrackingSigner:  tracking.NewSigner([]byte("test-tracking-key")),
			})

			_, err := usecase.SendEmail(
				context.Background(), testTenantID, tc.req(suppressedAddress),
			)
			if err == nil {
				t.Fatal("SendEmail() accepted a message to a suppressed address")
			}
			if len(outboxRepo.emails) != 0 {
				t.Errorf("%d messages were queued, want 0", len(outboxRepo.emails))
			}
		})
	}
}

// fixedSuppressionRepo suppresses exactly the addresses it is given.
type fixedSuppressionRepo struct {
	suppressed map[string]string
}

func (m *fixedSuppressionRepo) CreateMany(context.Context, []*suppressionentities.Suppression) (int, error) {
	return 0, nil
}

func (m *fixedSuppressionRepo) Create(context.Context, *suppressionentities.Suppression) error {
	return nil
}
func (m *fixedSuppressionRepo) Delete(context.Context, string, string) error { return nil }

func (m *fixedSuppressionRepo) GetByEmail(
	_ context.Context, _, email string,
) (*suppressionentities.Suppression, error) {
	if reason, ok := m.suppressed[strings.ToLower(strings.TrimSpace(email))]; ok {
		return &suppressionentities.Suppression{Email: email, Reason: reason}, nil
	}
	return nil, nil
}

func (m *fixedSuppressionRepo) GetByEmails(
	_ context.Context, _ string, emails []string,
) (map[string]*suppressionentities.Suppression, error) {
	found := make(map[string]*suppressionentities.Suppression)
	for _, email := range emails {
		key := strings.ToLower(strings.TrimSpace(email))
		if reason, ok := m.suppressed[key]; ok {
			found[key] = &suppressionentities.Suppression{Email: key, Reason: reason}
		}
	}
	return found, nil
}

func (m *fixedSuppressionRepo) List(
	context.Context, string, int, string,
) ([]*suppressionentities.Suppression, string, error) {
	return nil, "", nil
}
