package usecases

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/qontaktest"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// sendOne sends to one number and gives the delivery.
func (e *env) sendOne(p *entities.Provider, template string) *entities.Delivery {
	e.t.Helper()
	res, err := e.sends.Send(e.t.Context(), storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: template, Recipients: recipients("628110001")})
	if err != nil {
		e.t.Fatal(err)
	}
	e.worker.RunOnce(e.t.Context())
	_, ds, err := e.sends.Get(e.t.Context(), storetest.TenantA, res.Message.ID)
	if err != nil || len(ds) != 1 {
		e.t.Fatalf("deliveries = %+v, %v", ds, err)
	}
	return ds[0]
}

// answers are what the details page shows for a delivery: the answer to the
// send, then the delivery result.
func (e *env) answers(messageID, deliveryID string, want int) []*panmailv1.ProviderResponse {
	e.t.Helper()
	got := responses.Of(e.sends.Responses(e.t.Context(), storetest.TenantA, messageID), deliveryID)
	if len(got) != want {
		e.t.Fatalf("%d responses, want %d: %v", len(got), want, got)
	}
	for _, r := range got {
		if !json.Valid([]byte(r.Body)) {
			e.t.Errorf("not JSON: %s", r.Body)
		}
	}
	return got
}

func TestQontakAnswersAreKept(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	secret := connect(t, e, p)
	d := e.sendOne(p, qontaktest.TemplateID)
	r := e.answers(d.MessageID, d.ID, 1)[0]
	if r.Kind != panmailv1.ProviderResponseKind_PROVIDER_RESPONSE_KIND_SEND || r.Source != "Qontak" || r.Via != "" ||
		r.HttpStatus == 0 || !strings.Contains(r.Body, d.BroadcastID) {
		t.Errorf("answer to the send = %+v", r)
	}

	// The log is kept even while it says nothing new.
	e.setLog(d.BroadcastID, qontak.BroadcastLogEntry{ContactPhoneNumber: "628110002", Status: "read"},
		qontak.BroadcastLogEntry{ContactPhoneNumber: "+628110001", Status: "pending"})
	e.clock.add(2 * time.Minute)
	e.worker.CheckStatuses(t.Context())
	r = e.answers(d.MessageID, d.ID, 2)[1]
	if r.Via != "broadcast log" || !strings.Contains(r.Body, `"pending"`) || strings.Contains(r.Body, "628110002") {
		t.Errorf("from the log = %+v", r)
	}

	hook := qontaktest.BroadcastStatus(d.BroadcastID, "log-1", "+628110001", "failed", "Message undeliverable", e.clock.now())
	if err := e.hook(t.Context(), p.ID, secret, hook); err != nil {
		t.Fatal(err)
	}
	r = e.answers(d.MessageID, d.ID, 2)[1]
	if r.Via != "webhook" || r.Source != "Qontak" || !strings.Contains(r.Body, "Message undeliverable") {
		t.Errorf("from the webhook = %+v", r)
	}
	if got := e.sends.Responses(t.Context(), storetest.TenantB, d.MessageID); len(got) != 0 {
		t.Errorf("another tenant reads %+v", got)
	}
}

func TestABroadcastsAnswerIsTheWholeSends(t *testing.T) {
	e := newEnv(t)
	p := e.provider()
	res, err := e.sends.Send(t.Context(), storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Mode: entities.ModeBulk, Recipients: recipients("628110001", "628110002"),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunBulk(t.Context())
	e.answers(res.Message.ID, "", 0)
	e.clock.add(importPoll)
	e.worker.RunBulk(t.Context())
	m, _, _ := e.sends.Get(t.Context(), storetest.TenantA, res.Message.ID)
	if r := e.answers(m.ID, "", 1)[0]; m.BroadcastID == "" || !strings.Contains(r.Body, m.BroadcastID) {
		t.Errorf("answer = %+v of %+v", r, m)
	}
}

func TestMetaAnswersAreKept(t *testing.T) {
	e := newEnv(t)
	p := e.metaProvider(newMetaFake(t))
	d := e.sendOne(p, "mt1")
	if r := e.answers(d.MessageID, d.ID, 1)[0]; r.Source != "Meta" || !strings.Contains(r.Body, d.BroadcastID) {
		t.Errorf("answer to the send = %+v", r)
	}
	setup, err := e.providers.ConnectWebhooks(t.Context(), storetest.TenantA, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	status := `{"id":"` + d.BroadcastID + `","status":"failed","recipient_id":"628110001","errors":[{"code":131026,"title":"Message undeliverable"}]}`
	body := `{"object":"whatsapp_business_account","entry":[{"id":"1","changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"` +
		metaPhoneID + `"},"statuses":["junk",` + status + `]}}]}]}`
	secret := setup.URL[strings.LastIndex(setup.URL, "/")+1:]
	stored, _ := e.repo.GetProvider(t.Context(), storetest.TenantA, p.ID, true)
	if err := metaPost(t, e, p.ID, secret, body, stored.SigningSecret); err != nil {
		t.Fatal(err)
	}
	if r := e.answers(d.MessageID, d.ID, 2)[1]; r.Via != "webhook" || r.Body != status {
		t.Errorf("delivery result = %+v", r)
	}
}

func TestTwilioAnswersAreKept(t *testing.T) {
	e := newEnv(t)
	f := newTwilioFake(t)
	e.worker.SetPublicURL(func() string { return e.publicURL })
	e.inbox.SetPublicURL(func() string { return e.publicURL })
	p, err := e.providers.Create(t.Context(), storetest.TenantA, &entities.Provider{
		Name: "twilio", Kind: entities.KindTwilio, ClientID: twilioSID, ClientSecret: twilioToken, BaseURL: f.URL, ChannelIntegrationID: twilioSender,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.templates.Sync(t.Context(), storetest.TenantA, p.ID); err != nil {
		t.Fatal(err)
	}
	d := e.sendOne(p, twilioContent)
	if r := e.answers(d.MessageID, d.ID, 1)[0]; r.Source != "Twilio" || !strings.Contains(r.Body, d.BroadcastID) {
		t.Errorf("answer to the send = %+v", r)
	}
	if err := twilioPost(e, p.ID, StatusSegment, url.Values{
		"AccountSid": {twilioSID}, "MessageSid": {d.BroadcastID}, "MessageStatus": {"delivered"}, "To": {"whatsapp:+628110001"},
	}, twilioToken); err != nil {
		t.Fatal(err)
	}
	want := `{"AccountSid":"` + twilioSID + `","MessageSid":"` + d.BroadcastID + `","MessageStatus":"delivered","To":"whatsapp:+628110001"}`
	if r := e.answers(d.MessageID, d.ID, 2)[1]; r.Body != want {
		t.Errorf("delivery result = %s", r.Body)
	}
}
