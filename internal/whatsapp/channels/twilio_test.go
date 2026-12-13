package channels

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// testSID is shaped like an Account SID, built at run time so that no SID-like
// literal sits in the source.
var testSID = "AC" + strings.Repeat("0a", 16)

const (
	testToken   = "auth-token"
	testContent = "HX0123456789abcdef0123456789abcdef"
)

func TestTwilioRefusesBadCredentials(t *testing.T) {
	if _, err := NewTwilio(http.DefaultClient, TwilioBaseURL, TwilioContentBaseURL, "AC123", testToken); err == nil {
		t.Error("took a short SID")
	}
	if _, err := NewTwilio(http.DefaultClient, TwilioBaseURL, TwilioContentBaseURL, testSID, ""); err == nil {
		t.Error("took no token")
	}
}

func TestTwilioLookUpAndNumbers(t *testing.T) {
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /2010-04-01/Accounts/" + testSID + ".json": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]any{"sid": testSID, "friendly_name": "Toko Budi", "status": "active"})
		},
	})
	tw, err := NewTwilio(srv.Client(), srv.URL, srv.URL, testSID, testToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Numbers(context.Background()); !errors.Is(err, ErrCannotList) {
		t.Errorf("Numbers: %v", err)
	}
	n, err := tw.LookUp(context.Background(), "+1 415-523-8886")
	if err != nil || n.SenderID != "14155238886" || n.AccountName != "Toko Budi" {
		t.Fatalf("LookUp = %+v, %v", n, err)
	}
	user, pass, _ := (&http.Request{Header: http.Header{"Authorization": {(*calls)[0].auth}}}).BasicAuth()
	if user != testSID || pass != testToken {
		t.Errorf("basic auth %q", (*calls)[0].auth)
	}
}

func TestTwilioSendTemplate(t *testing.T) {
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /2010-04-01/Accounts/" + testSID + "/Messages.json": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 201, map[string]any{"sid": "SM1", "status": "queued"})
		},
	})
	tw, _ := NewTwilio(srv.Client(), srv.URL, srv.URL, testSID, testToken)
	sent, err := tw.SendTemplate(context.Background(), "14155238886", TemplateSend{
		ToNumber: "628110001", TemplateID: testContent, Values: []string{"Budi", "A1"},
		StatusURL: "https://panmail.example/hooks/whatsapp/p1/status",
	})
	if err != nil || sent.ID != "SM1" {
		t.Fatalf("SendTemplate = %+v, %v", sent, err)
	}
	form, _ := url.ParseQuery(string((*calls)[0].body))
	if form.Get("From") != "whatsapp:+14155238886" || form.Get("To") != "whatsapp:+628110001" ||
		form.Get("ContentSid") != testContent || form.Get("StatusCallback") == "" {
		t.Errorf("form %v", form)
	}
	var vars map[string]string
	if json.Unmarshal([]byte(form.Get("ContentVariables")), &vars) != nil || vars["1"] != "Budi" || vars["2"] != "A1" {
		t.Errorf("variables %q", form.Get("ContentVariables"))
	}
	var ve *ValidationError
	if _, err := tw.SendTemplate(context.Background(), "1", TemplateSend{TemplateID: "123"}); !errors.As(err, &ve) {
		t.Errorf("no Content SID: %v", err)
	}
	if _, err := tw.SendTemplate(context.Background(), "1", TemplateSend{TemplateID: testContent, Buttons: []Button{{}}}); !errors.As(err, &ve) {
		t.Errorf("buttons: %v", err)
	}
}

func TestTwilioErrors(t *testing.T) {
	srv, _ := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /2010-04-01/Accounts/" + testSID + "/Messages.json": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 401, map[string]any{"code": 20003, "message": "Authenticate", "status": 401})
		},
	})
	tw, _ := NewTwilio(srv.Client(), srv.URL, srv.URL, testSID, testToken)
	_, err := tw.Reply(context.Background(), "1", Reply{ToNumber: "2", Type: TypeText, Text: "hi"})
	var api *APIError
	if !errors.As(err, &api) || !api.Credential || api.Code != "20003" {
		t.Fatalf("error %v", err)
	}
}

func TestTwilioTemplatesAndCreate(t *testing.T) {
	var srvURL string
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/ContentAndApprovals": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("Page") == "" {
				writeJSON(w, 200, map[string]any{
					"contents": []any{map[string]any{
						"sid": testContent, "friendly_name": "order_shipped", "language": "id",
						"types":             map[string]any{"twilio/text": map[string]string{"body": "Hi {{1}}, order {{2}} shipped."}},
						"approval_requests": map[string]any{"name": "order_shipped", "category": "UTILITY", "status": "approved"},
					}},
					"meta": map[string]any{"next_page_url": srvURL + "/v1/ContentAndApprovals?Page=1"},
				})
				return
			}
			writeJSON(w, 200, map[string]any{"contents": []any{map[string]any{"sid": "HX2", "friendly_name": "draft", "language": "en",
				"types": map[string]any{"twilio/text": map[string]string{"body": "Hello"}}}}, "meta": map[string]any{}})
		},
		"POST /v1/Content": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 201, map[string]any{"sid": "HX9"})
		},
		"POST /v1/Content/HX9/ApprovalRequests/whatsapp": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 201, map[string]any{"name": "promo", "category": "MARKETING"})
		},
	})
	srvURL = srv.URL
	tw, _ := NewTwilio(srv.Client(), srv.URL, srv.URL, testSID, testToken)
	ts, err := tw.Templates(context.Background())
	if err != nil || len(ts) != 2 {
		t.Fatalf("Templates = %+v, %v", ts, err)
	}
	if ts[0].ID != testContent || ts[0].Status != "APPROVED" || ts[0].Category != "UTILITY" || ts[0].Variables != 2 {
		t.Errorf("first %+v", ts[0])
	}
	if ts[1].Status != "UNSUBMITTED" {
		t.Errorf("second %+v", ts[1])
	}
	if err := tw.CreateTemplate(context.Background(), NewTemplate{Name: "promo", Category: "MARKETING", Language: "en", Body: "Sale {{1}}", BodyExamples: []string{"50%"}}); err != nil {
		t.Fatal(err)
	}
	last := (*calls)[len(*calls)-1]
	if last.path != "/v1/Content/HX9/ApprovalRequests/whatsapp" || !strings.Contains(string(last.body), `"MARKETING"`) {
		t.Errorf("approval request %s %s", last.path, last.body)
	}
	var ve *ValidationError
	if err := tw.CreateTemplate(context.Background(), NewTemplate{Name: "x", Body: "y", Footer: "z"}); !errors.As(err, &ve) {
		t.Errorf("a footer: %v", err)
	}
}

func TestVerifyTwilio(t *testing.T) {
	const full = "https://panmail.example/hooks/whatsapp/p1/status?x=1"
	form := url.Values{"MessageSid": {"SM1"}, "MessageStatus": {"delivered"}, "AccountSid": {testSID}}
	// The signed text, written out: the URL, then each name and value in
	// name order.
	signed := full + "AccountSid" + testSID + "MessageSid" + "SM1" + "MessageStatus" + "delivered"
	mac := hmac.New(sha1.New, []byte(testToken))
	mac.Write([]byte(signed))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !VerifyTwilio(testToken, full, form, sig) {
		t.Fatal("a good signature was refused")
	}
	if VerifyTwilio(testToken, full+"&y=2", form, sig) || VerifyTwilio("other", full, form, sig) || VerifyTwilio(testToken, full, form, "") {
		t.Error("a bad signature was accepted")
	}
	form.Set("MessageStatus", "read")
	if VerifyTwilio(testToken, full, form, sig) {
		t.Error("a changed parameter was accepted")
	}
}

func TestParseTwilio(t *testing.T) {
	now := time.Unix(1700000000, 0)
	in := ParseTwilio(url.Values{
		"MessageSid": {"SM1"}, "MessageStatus": {"undelivered"}, "ErrorCode": {"63016"},
		"From": {"whatsapp:+14155238886"}, "To": {"whatsapp:+628110001"},
	}, now)
	if len(in.Statuses) != 1 || in.Statuses[0].Status != "failed" || in.Statuses[0].Recipient != "628110001" ||
		in.Statuses[0].SenderID != "14155238886" || !strings.Contains(in.Statuses[0].Error, "63016") {
		t.Fatalf("status %+v", in)
	}
	in = ParseTwilio(url.Values{
		"MessageSid": {"SM3"}, "MessageStatus": {"undelivered"}, "ErrorCode": {"63003"},
		"ErrorMessage": {"Channel could not find To address"},
		"From":         {"whatsapp:+14155238886"}, "To": {"whatsapp:+628110009"},
	}, now)
	if len(in.Statuses) != 1 || !strings.HasPrefix(in.Statuses[0].Error, "Not on WhatsApp") ||
		!strings.Contains(in.Statuses[0].Error, "63003") {
		t.Fatalf("not on WhatsApp %+v", in)
	}
	in = ParseTwilio(url.Values{
		"MessageSid": {"SM2"}, "SmsStatus": {"received"}, "From": {"whatsapp:+628110001"}, "To": {"whatsapp:+14155238886"},
		"Body": {"Halo"}, "ProfileName": {"Budi"}, "WaId": {"628110001"},
		"NumMedia": {"1"}, "MediaUrl0": {"https://api.twilio.com/media/ME1"}, "MediaContentType0": {"image/jpeg"},
	}, now)
	if len(in.Messages) != 1 {
		t.Fatalf("message %+v", in)
	}
	m := in.Messages[0]
	if m.SenderID != "14155238886" || m.From != "628110001" || m.Name != "Budi" || m.Type != TypeImage ||
		m.MediaURL != "https://api.twilio.com/media/ME1" || m.Text != "Halo" || !m.At.Equal(now) {
		t.Errorf("message %+v", m)
	}
	if in := ParseTwilio(url.Values{"MessageSid": {"SM3"}, "From": {"+628110001"}, "Body": {"sms"}}, now); len(in.Messages) != 0 {
		t.Errorf("an SMS was read as WhatsApp: %+v", in)
	}
}
