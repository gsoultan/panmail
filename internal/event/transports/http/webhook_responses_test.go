package http

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gsoultan/panmail/internal/responses"
)

type savedResponses []responses.Response

func (s *savedResponses) Save(_ context.Context, r responses.Response) { *s = append(*s, r) }

// Each mail service's delivery result is kept as that service wrote it, one
// event at a time and without the webhook's signature. What a reader does
// with the message is not one.
func TestWebhooksKeepDeliveryResults(t *testing.T) {
	sg := `{"email":"To@example.com","event":"bounce","sg_message_id":"abc.recvd-1","reason":"550 no such user"}`
	mg := `{"event":"failed","recipient":"to@example.com","message":{"headers":{"message-id":"m-1@mg"}}}`
	pm := `{"RecordType":"Delivery","MessageID":"m-1","Recipient":"to@example.com"}`
	ses := `{"notificationType":"Delivery","mail":{"messageId":"m-1","destination":["to@example.com"]},"delivery":{"recipients":["to@example.com"]}}`
	gen := `{"event":"delivered","recipient":"to@example.com","message_id":"m-1"}`
	for source, tc := range map[string]struct {
		post     func(h *WebhookHandler)
		id, body string
	}{
		"SendGrid": {func(h *WebhookHandler) {
			h.handleSendGrid(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "t", "p",
				[]byte(`[{"email":"to@example.com","event":"open","sg_message_id":"abc"},`+sg+`]`))
		}, "abc.recvd-1", sg},
		"Mailgun": {func(h *WebhookHandler) {
			h.handleMailgun(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "t", "p",
				[]byte(`{"signature":{"token":"x"},"event-data":`+mg+`}`))
		}, "m-1@mg", mg},
		"Postmark": {func(h *WebhookHandler) {
			h.handlePostmark(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "t", "p", []byte(pm))
			h.handlePostmark(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "t", "p",
				[]byte(`{"RecordType":"Open","MessageID":"m-1","Recipient":"to@example.com"}`))
		}, "m-1", pm},
		"SES": {func(h *WebhookHandler) { h.recordSESNotification(t.Context(), "t", "p", []byte(ses)) }, "m-1", ses},
		"Webhook": {func(h *WebhookHandler) {
			h.handleGeneric(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "t", "p", []byte(gen))
		}, "m-1", gen},
	} {
		h, _ := newTestHandler()
		var got savedResponses
		tc.post(h.WithResponses(&got))
		if len(got) != 1 {
			t.Errorf("%s: %d kept, want 1: %+v", source, len(got), got)
			continue
		}
		r := got[0]
		if r.Source != source || r.Via != "webhook" || r.Kind != responses.KindDelivery || r.Channel != responses.ChannelEmail ||
			r.TenantID != "t" || r.ExternalID != tc.id || r.Subject != "to@example.com" || r.Body != tc.body {
			t.Errorf("%s: kept %+v", source, r)
		}
	}
}
