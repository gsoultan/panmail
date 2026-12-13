package usecases

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// twilioSID is shaped like an Account SID, built at run time so that no SID-like
// literal sits in the source.
var twilioSID = "AC" + strings.Repeat("0a", 16)

// fakeProvider is a small stand-in for Meta's Graph API or Twilio's two
// APIs: canned answers by "METHOD path", and every call kept.
type fakeProvider struct {
	*httptest.Server
	mu    sync.Mutex
	calls []fakeCall
	seq   int
}

type fakeCall struct {
	route string
	body  []byte
}

func newFakeProvider(t *testing.T, routes map[string]func(f *fakeProvider, w http.ResponseWriter, r *http.Request)) *fakeProvider {
	t.Helper()
	f := &fakeProvider{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.calls = append(f.calls, fakeCall{route, b})
		f.seq++
		f.mu.Unlock()
		h, ok := routes[route]
		if !ok {
			http.Error(w, `{"error":{"message":"no route"}}`, http.StatusNotFound)
			return
		}
		h(f, w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProvider) to(route string) []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeCall
	for _, c := range f.calls {
		if c.route == route {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeProvider) next() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seq
}

func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const (
	metaWABA      = "102290129340398"
	metaPhoneID   = "106540352242922"
	metaAppSecret = "app-secret"
)

func newMetaFake(t *testing.T) *fakeProvider {
	return newFakeProvider(t, map[string]func(*fakeProvider, http.ResponseWriter, *http.Request){
		"GET /" + metaWABA + "/phone_numbers": func(_ *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 200, map[string]any{"data": []any{map[string]string{
				"id": metaPhoneID, "display_phone_number": "+62 811-2345-678", "verified_name": "Toko Budi",
			}}})
		},
		"GET /" + metaWABA + "/message_templates": func(_ *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 200, map[string]any{"data": []any{map[string]any{
				"id": "mt1", "name": "order_shipped", "language": "id", "status": "APPROVED", "category": "UTILITY",
				"components": []any{map[string]any{"type": "BODY", "text": "Hi {{1}}, order {{2}} shipped."}},
			}}})
		},
		"POST /" + metaPhoneID + "/messages": func(f *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 200, map[string]any{"messages": []any{map[string]string{"id": fmt.Sprintf("wamid.%d", f.next())}}})
		},
	})
}

func (e *env) metaProvider(f *fakeProvider) *entities.Provider {
	e.t.Helper()
	p, err := e.providers.Create(context.Background(), storetest.TenantA, &entities.Provider{
		Name: "meta", Kind: entities.KindMeta, ClientID: metaWABA, ClientSecret: "EAAG-token",
		SigningSecret: metaAppSecret, BaseURL: f.URL, ChannelIntegrationID: metaPhoneID,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.templates.Sync(context.Background(), storetest.TenantA, p.ID); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func metaPost(t *testing.T, e *env, providerID, secret, body string, secretKey string) error {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(body))
	_, err := e.inbox.HandleWebhook(context.Background(), providerID, secret, WebhookCall{
		Method: http.MethodPost, Body: []byte(body),
		Header: http.Header{"X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(mac.Sum(nil))}},
	})
	return err
}

func TestMetaProviderEndToEnd(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newMetaFake(t)

	var inv *InvalidError
	if _, err := e.providers.Create(ctx, storetest.TenantA, &entities.Provider{
		Name: "no app secret", Kind: entities.KindMeta, ClientID: metaWABA, ClientSecret: "tok",
		BaseURL: f.URL, ChannelIntegrationID: metaPhoneID,
	}); !errors.As(err, &inv) {
		t.Fatalf("without the app secret: %v", err)
	}
	p := e.metaProvider(f)
	if p.Kind != entities.KindMeta || p.PhoneNumber != "628112345678" || p.AccountName != "Toko Budi" || p.SigningSecret != "" {
		t.Fatalf("provider = %+v", p)
	}
	nums, err := e.providers.Discover(ctx, storetest.TenantA, p.ID, Credentials{})
	if err != nil || len(nums) != 1 || nums[0].ChannelIntegrationID != metaPhoneID {
		t.Fatalf("Discover = %+v, %v", nums, err)
	}
	if _, err := e.providers.Update(ctx, storetest.TenantA, &entities.Provider{
		ID: p.ID, Name: "meta", Kind: entities.KindTwilio, ClientID: metaWABA, BaseURL: f.URL, ChannelIntegrationID: metaPhoneID,
	}); !errors.As(err, &inv) {
		t.Errorf("kind changed: %v", err)
	}
	// A new app secret alone keeps the access token.
	if _, err := e.providers.Update(ctx, storetest.TenantA, &entities.Provider{
		ID: p.ID, Name: "meta", ClientID: metaWABA, SigningSecret: "new-app-secret", BaseURL: f.URL, ChannelIntegrationID: metaPhoneID,
	}); err != nil {
		t.Fatal(err)
	}
	stored, _ := e.repo.GetProvider(ctx, storetest.TenantA, p.ID, true)
	if stored.ClientSecret != "EAAG-token" || stored.SigningSecret != "new-app-secret" || stored.Kind != entities.KindMeta {
		t.Fatalf("stored secrets = %q, %q", stored.ClientSecret, stored.SigningSecret)
	}

	if _, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: "mt1", Mode: entities.ModeBulk, Recipients: recipients("628110001"),
	}); !errors.As(err, &inv) {
		t.Errorf("a bulk send through Meta: %v", err)
	}
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: "mt1", Recipients: recipients("628110001")})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunOnce(ctx)
	sends := f.to("POST /" + metaPhoneID + "/messages")
	if len(sends) != 1 || !strings.Contains(string(sends[0].body), `"name":"order_shipped"`) ||
		!strings.Contains(string(sends[0].body), `"text":"INV-628110001"`) {
		t.Fatalf("sends = %+v", sends)
	}
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if ds[0].Outcome != entities.OutcomeAccepted || !strings.HasPrefix(ds[0].BroadcastID, "wamid.") {
		t.Fatalf("delivery = %+v", ds[0])
	}

	setup, err := e.providers.ConnectWebhooks(ctx, storetest.TenantA, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := e.publicURL + WebhookPath + p.ID + "/"
	if !strings.HasPrefix(setup.URL, prefix) || setup.VerifyToken == "" || setup.Provider.WebhookConnectedAt.IsZero() {
		t.Fatalf("setup = %+v", setup)
	}
	secret := strings.TrimPrefix(setup.URL, prefix)

	hello := url.Values{"hub.mode": {"subscribe"}, "hub.verify_token": {setup.VerifyToken}, "hub.challenge": {"1158201444"}}
	if got, err := e.inbox.HandleWebhook(ctx, p.ID, secret, WebhookCall{Method: http.MethodGet, Query: hello}); err != nil || got != "1158201444" {
		t.Errorf("handshake = %q, %v", got, err)
	}
	hello.Set("hub.verify_token", "guess")
	if _, err := e.inbox.HandleWebhook(ctx, p.ID, secret, WebhookCall{Method: http.MethodGet, Query: hello}); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("handshake with a wrong token: %v", err)
	}

	status := `{"object":"whatsapp_business_account","entry":[{"id":"` + metaWABA + `","changes":[{"field":"messages","value":{
		"metadata":{"phone_number_id":"` + metaPhoneID + `"},
		"statuses":[{"id":"` + ds[0].BroadcastID + `","status":"delivered","recipient_id":"628110001"}]}}]}]}`
	if err := metaPost(t, e, p.ID, secret, status, metaAppSecret); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("signed with the old app secret: %v", err)
	}
	if err := metaPost(t, e, p.ID, "wrong", status, "new-app-secret"); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("wrong URL secret: %v", err)
	}
	if err := metaPost(t, e, p.ID, secret, status, "new-app-secret"); err != nil {
		t.Fatal(err)
	}
	_, ds, _ = e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if ds[0].Status != entities.StatusDelivered {
		t.Errorf("after the status: %+v", ds[0])
	}

	inbound := `{"object":"whatsapp_business_account","entry":[{"id":"` + metaWABA + `","changes":[{"field":"messages","value":{
		"metadata":{"phone_number_id":"` + metaPhoneID + `"},
		"contacts":[{"profile":{"name":"Budi"},"wa_id":"628110001"}],
		"messages":[{"from":"628110001","id":"wamid.IN1","timestamp":"` + fmt.Sprint(e.clock.now().Unix()) + `","type":"text","text":{"body":"Sudah sampai?"}}]}}]}]}`
	for range 2 { // Meta retries; the message is kept once.
		if err := metaPost(t, e, p.ID, secret, inbound, "new-app-secret"); err != nil {
			t.Fatal(err)
		}
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, p.ID, "", 0, time.Time{})
	if len(convs) != 1 || convs[0].CustomerNumber != "628110001" || convs[0].Unread != 1 {
		t.Fatalf("conversations = %+v", convs)
	}
	reply, err := e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, Reply{Text: "Ya, hari ini."})
	if err != nil {
		t.Fatal(err)
	}
	sends = f.to("POST /" + metaPhoneID + "/messages")
	last := string(sends[len(sends)-1].body)
	if !strings.Contains(last, `"type":"text"`) || !strings.Contains(last, `"to":"628110001"`) || !strings.Contains(last, "Ya, hari ini.") {
		t.Errorf("reply body = %s", last)
	}
	read := `{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{
		"metadata":{"phone_number_id":"` + metaPhoneID + `"},
		"statuses":[{"id":"` + reply.QontakID + `","status":"read","recipient_id":"628110001"}]}}]}]}`
	if err := metaPost(t, e, p.ID, secret, read, "new-app-secret"); err != nil {
		t.Fatal(err)
	}
	_, msgs, _ := e.inbox.Messages(ctx, storetest.TenantA, convs[0].ID, 0, time.Time{})
	if len(msgs) != 2 || msgs[0].Status != entities.StatusRead {
		t.Errorf("messages = %+v", msgs)
	}
	if err := e.inbox.MarkRead(ctx, storetest.TenantA, convs[0].ID); err != nil {
		t.Errorf("MarkRead: %v", err)
	}

	tpl := `{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"message_template_status_update","value":{
		"event":"REJECTED","message_template_id":"mt1","message_template_name":"order_shipped","message_template_language":"id","reason":"INVALID_FORMAT"}}]}]}`
	if err := metaPost(t, e, p.ID, secret, tpl, "new-app-secret"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.repo.GetTemplate(ctx, storetest.TenantA, p.ID, "mt1"); got == nil || got.Status != "REJECTED" || got.Body == "" {
		t.Errorf("template after the verdict = %+v", got)
	}
}

const (
	twilioToken   = "twilio-auth-token"
	twilioSender  = "14155238886"
	twilioContent = "HX0123456789abcdef0123456789abcdef"
)

func newTwilioFake(t *testing.T) *fakeProvider {
	return newFakeProvider(t, map[string]func(*fakeProvider, http.ResponseWriter, *http.Request){
		"GET /2010-04-01/Accounts/" + twilioSID + ".json": func(_ *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 200, map[string]any{"sid": twilioSID, "friendly_name": "Toko Budi", "status": "active"})
		},
		"POST /2010-04-01/Accounts/" + twilioSID + "/Messages.json": func(f *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 201, map[string]any{"sid": fmt.Sprintf("SM%d", f.next()), "status": "queued"})
		},
		"GET /v1/ContentAndApprovals": func(_ *fakeProvider, w http.ResponseWriter, _ *http.Request) {
			jsonReply(w, 200, map[string]any{"contents": []any{map[string]any{
				"sid": twilioContent, "friendly_name": "order_shipped", "language": "id",
				"types":             map[string]any{"twilio/text": map[string]string{"body": "Hi {{1}}, order {{2}} shipped."}},
				"approval_requests": map[string]any{"name": "order_shipped", "category": "UTILITY", "status": "approved"},
			}}, "meta": map[string]any{}})
		},
	})
}

// twilioPost signs form the way Twilio does, for the URL it was given.
func twilioPost(e *env, providerID, segment string, form url.Values, token string) error {
	uri := WebhookPath + providerID + "/" + segment
	var b strings.Builder
	b.WriteString(e.publicURL + uri)
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	for i := range keys { // a small sort, to stay independent of the code under test
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	for _, k := range keys {
		b.WriteString(k + form.Get(k))
	}
	mac := hmac.New(sha1.New, []byte(token))
	mac.Write([]byte(b.String()))
	_, err := e.inbox.HandleWebhook(context.Background(), providerID, segment, WebhookCall{
		Method: http.MethodPost, RequestURI: uri, Body: []byte(form.Encode()),
		Header: http.Header{"X-Twilio-Signature": {base64.StdEncoding.EncodeToString(mac.Sum(nil))}},
	})
	return err
}

func TestTwilioProviderEndToEnd(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newTwilioFake(t)
	e.worker.SetPublicURL(func() string { return e.publicURL })
	e.inbox.SetPublicURL(func() string { return e.publicURL })

	var inv *InvalidError
	if _, err := e.providers.Discover(ctx, storetest.TenantA, "", Credentials{
		Kind: entities.KindTwilio, ClientID: twilioSID, ClientSecret: twilioToken, BaseURL: f.URL,
	}); !errors.As(err, &inv) {
		t.Errorf("Twilio listed numbers: %v", err)
	}
	p, err := e.providers.Create(ctx, storetest.TenantA, &entities.Provider{
		Name: "twilio", Kind: entities.KindTwilio, ClientID: twilioSID, ClientSecret: twilioToken,
		SigningSecret: "ignored", BaseURL: f.URL, ChannelIntegrationID: "+1 (415) 523-8886",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.ChannelIntegrationID != twilioSender || p.AccountName != "Toko Budi" {
		t.Fatalf("provider = %+v", p)
	}
	if stored, _ := e.repo.GetProvider(ctx, storetest.TenantA, p.ID, true); stored.SigningSecret != "" {
		t.Errorf("Twilio kept a signing secret: %q", stored.SigningSecret)
	}
	if _, err := e.templates.Sync(ctx, storetest.TenantA, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: twilioContent, Recipients: recipients("628110001"),
		Buttons: []channels.Button{{Index: "0", Type: "url", Value: "x"}},
	}); !errors.As(err, &inv) {
		t.Errorf("buttons through Twilio: %v", err)
	}
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: twilioContent, Recipients: recipients("628110001")})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunOnce(ctx)
	sends := f.to("POST /2010-04-01/Accounts/" + twilioSID + "/Messages.json")
	if len(sends) != 1 {
		t.Fatalf("%d sends", len(sends))
	}
	form, _ := url.ParseQuery(string(sends[0].body))
	statusURL := e.publicURL + WebhookPath + p.ID + "/" + StatusSegment
	if form.Get("ContentSid") != twilioContent || form.Get("From") != "whatsapp:+"+twilioSender ||
		form.Get("StatusCallback") != statusURL || !strings.Contains(form.Get("ContentVariables"), "INV-628110001") {
		t.Fatalf("send form = %v", form)
	}
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if ds[0].Outcome != entities.OutcomeAccepted || !strings.HasPrefix(ds[0].BroadcastID, "SM") {
		t.Fatalf("delivery = %+v", ds[0])
	}

	cb := url.Values{
		"AccountSid": {twilioSID}, "MessageSid": {ds[0].BroadcastID}, "MessageStatus": {"read"},
		"From": {"whatsapp:+" + twilioSender}, "To": {"whatsapp:+628110001"},
	}
	if err := twilioPost(e, p.ID, StatusSegment, cb, "not-the-token"); !errors.Is(err, ErrWebhookRefused) {
		t.Errorf("a forged callback: %v", err)
	}
	if err := twilioPost(e, p.ID, StatusSegment, cb, twilioToken); err != nil {
		t.Fatal(err)
	}
	_, ds, _ = e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if ds[0].Status != entities.StatusRead {
		t.Errorf("after the callback: %+v", ds[0])
	}

	setup, err := e.providers.ConnectWebhooks(ctx, storetest.TenantA, p.ID)
	if err != nil || setup.StatusURL != statusURL || setup.VerifyToken != "" {
		t.Fatalf("setup = %+v, %v", setup, err)
	}
	secret := strings.TrimPrefix(setup.URL, e.publicURL+WebhookPath+p.ID+"/")
	in := url.Values{
		"AccountSid": {twilioSID}, "MessageSid": {"SMin1"}, "SmsStatus": {"received"}, "Body": {"Halo"},
		"From": {"whatsapp:+628110001"}, "To": {"whatsapp:+" + twilioSender}, "ProfileName": {"Budi"}, "WaId": {"628110001"}, "NumMedia": {"0"},
	}
	if err := twilioPost(e, p.ID, secret, in, twilioToken); err != nil {
		t.Fatal(err)
	}
	convs, _ := e.inbox.Conversations(ctx, storetest.TenantA, p.ID, "", 0, time.Time{})
	if len(convs) != 1 || convs[0].CustomerName != "Budi" {
		t.Fatalf("conversations = %+v", convs)
	}
	if _, err := e.inbox.Reply(ctx, storetest.TenantA, convs[0].ID, Reply{Text: "Halo juga"}); err != nil {
		t.Fatal(err)
	}
	sends = f.to("POST /2010-04-01/Accounts/" + twilioSID + "/Messages.json")
	form, _ = url.ParseQuery(string(sends[len(sends)-1].body))
	if form.Get("Body") != "Halo juga" || form.Get("To") != "whatsapp:+628110001" || form.Get("StatusCallback") != statusURL {
		t.Errorf("reply form = %v", form)
	}
	var pe *ProviderError
	if err := e.templates.Create(ctx, storetest.TenantA, p.ID, NewTemplate{
		Name: "x", Category: "UTILITY", Language: "en", Body: "Hi", Footer: "f",
	}); !errors.As(err, &inv) || errors.As(err, &pe) {
		t.Errorf("a footer through Twilio: %v", err)
	}
}
