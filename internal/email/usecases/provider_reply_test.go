package usecases

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gsoultan/gsmail"
	"github.com/gsoultan/gsmail/postmark"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	providerEntities "github.com/gsoultan/panmail/internal/email_provider/repositories/entities"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/pkg/tracking"
)

type savedResponses []responses.Response

func (s *savedResponses) Save(_ context.Context, r responses.Response) { *s = append(*s, r) }

type realFactory struct {
	providerEntities.ProviderFactory
	sender gsmail.Sender
}

func (f realFactory) CreateSender(*providerEntities.EmailProvider) (gsmail.Sender, error) {
	return f.sender, nil
}

// A mail API has no envelope, and its sender refuses a message that has one:
// every send through SendGrid, SES, Postmark or Mailgun failed on it. Each
// recipient gets one copy, addressed to them, and the API's answer about it
// is kept.
func TestAMailAPIGetsOneMessagePerRecipient(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct{ To, Cc, Bcc string }
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &m)
		asked = append(asked, m.To+m.Cc+m.Bcc)
		if len(asked) == 3 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"ErrorCode":406,"Message":"inactive recipient"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"MessageID":"pm-%d","Message":"OK"}`, len(asked))
	}))
	defer srv.Close()
	sender := postmark.NewSender("token")
	sender.BaseURL = srv.URL
	sender.SetRetryConfig(gsmail.RetryConfig{})

	var kept savedResponses
	u := NewSendEmailUsecase(SendEmailDeps{
		ProviderRepo: &mockProviderRepo{provider: &providerEntities.EmailProvider{
			ID: testProviderID, Name: "Postmark", Type: panmailv1.ProviderType_PROVIDER_TYPE_POSTMARK,
		}},
		EventUsecase: &mockEventUsecase{}, ProviderFactory: realFactory{sender: sender},
		Renderer: NewTemplateRenderer(), BaseURL: "http://localhost",
		TrackingSigner: tracking.NewSigner([]byte("test-tracking-key")), Responses: &kept,
	})
	_, err := u.SendEmail(context.WithValue(t.Context(), SkipOutboxKey, true), testTenantID, &panmailv1.SendEmailRequest{
		ProviderId: testProviderID, From: "from@example.com", To: []string{"to@example.com"},
		Cc: []string{"cc@example.com"}, Bcc: []string{"bcc@example.com"}, Subject: "Hello", BodyText: "hi",
	})
	if err == nil {
		t.Error("the refused recipient was not reported")
	}
	if want := []string{"to@example.com", "cc@example.com", "bcc@example.com"}; !slices.Equal(asked, want) {
		t.Fatalf("Postmark was asked to send to %q, want %q", asked, want)
	}
	if len(kept) != 3 {
		t.Fatalf("kept %+v", kept)
	}
	for i, r := range kept {
		if r.Source != "Postmark" || r.Subject != asked[i] || r.MessageID == "" || r.TenantID != testTenantID ||
			r.Kind != responses.KindSend || r.Channel != responses.ChannelEmail {
			t.Errorf("kept %+v", r)
		}
	}
	if kept[0].HTTPStatus != 200 || kept[0].ExternalID != "pm-1" || kept[2].HTTPStatus != 422 || kept[2].ExternalID != "" {
		t.Errorf("kept %+v", kept)
	}
}
