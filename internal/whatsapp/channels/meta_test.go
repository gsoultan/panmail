package channels

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testWABA    = "102290129340398"
	testPhoneID = "106540352242922"
)

type recorded struct {
	method, path, query, auth string
	body                      []byte
}

// fakeAPI answers by "METHOD path" and records every call.
func fakeAPI(t *testing.T, routes map[string]func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *[]recorded) {
	t.Helper()
	var calls []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), b})
		h, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			http.Error(w, `{"error":{"message":"no route"}}`, http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestMetaRefusesBadCredentials(t *testing.T) {
	if _, err := NewMeta(http.DefaultClient, MetaBaseURL, "not-a-number", "tok"); err == nil {
		t.Error("took a WABA id with letters")
	}
	if _, err := NewMeta(http.DefaultClient, MetaBaseURL, testWABA, ""); err == nil {
		t.Error("took no token")
	}
}

func TestMetaNumbersAndLookUp(t *testing.T) {
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /" + testWABA + "/phone_numbers": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]any{"data": []map[string]any{
				{"id": testPhoneID, "display_phone_number": "+62 811-2345-678", "verified_name": "Toko Budi"},
			}})
		},
	})
	m, err := NewMeta(srv.Client(), srv.URL, testWABA, "EAAG")
	if err != nil {
		t.Fatal(err)
	}
	n, err := m.LookUp(context.Background(), testPhoneID)
	if err != nil || n.PhoneNumber != "628112345678" || n.AccountName != "Toko Budi" || !n.Cloud {
		t.Fatalf("LookUp = %+v, %v", n, err)
	}
	if (*calls)[0].auth != "Bearer EAAG" {
		t.Errorf("auth %q", (*calls)[0].auth)
	}
	var ve *ValidationError
	if _, err := m.LookUp(context.Background(), "999"); !errors.As(err, &ve) {
		t.Errorf("a number of another account: %v", err)
	}
}

func TestMetaSendTemplate(t *testing.T) {
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /" + testPhoneID + "/messages": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]any{
				"messaging_product": "whatsapp", "contacts": []any{map[string]string{"input": "628110001", "wa_id": "628110001"}},
				"messages": []any{map[string]string{"id": "wamid.ABC"}},
			})
		},
	})
	m, _ := NewMeta(srv.Client(), srv.URL, testWABA, "tok")
	sent, err := m.SendTemplate(context.Background(), testPhoneID, TemplateSend{
		ToNumber: "628110001", TemplateName: "order_shipped", Language: "id", Values: []string{"Budi", "A1"},
		Header:  &Header{Format: "IMAGE", Params: []KeyValue{{Key: "url", Value: "https://x.example/a.png"}}},
		Buttons: []Button{{Index: "0", Type: "url", Value: "A1"}},
	})
	if err != nil || sent.ID != "wamid.ABC" {
		t.Fatalf("SendTemplate = %+v, %v", sent, err)
	}
	var body struct {
		Product  string `json:"messaging_product"`
		To       string `json:"to"`
		Type     string `json:"type"`
		Template struct {
			Name     string            `json:"name"`
			Language map[string]string `json:"language"`
			Comps    []metaComponent   `json:"components"`
		} `json:"template"`
	}
	if err := json.Unmarshal((*calls)[0].body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Product != "whatsapp" || body.To != "628110001" || body.Type != "template" ||
		body.Template.Name != "order_shipped" || body.Template.Language["code"] != "id" || len(body.Template.Comps) != 3 {
		t.Fatalf("body %s", (*calls)[0].body)
	}
	if c := body.Template.Comps[1]; c.Type != "body" || c.Parameters[1].Text != "A1" {
		t.Errorf("body component %+v", c)
	}
	if c := body.Template.Comps[0]; c.Type != "header" || c.Parameters[0].Image == nil || c.Parameters[0].Image.Link != "https://x.example/a.png" {
		t.Errorf("header component %+v", c)
	}
	if c := body.Template.Comps[2]; c.Type != "button" || c.SubType != "url" || c.Index != "0" {
		t.Errorf("button component %+v", c)
	}
}

func TestMetaErrors(t *testing.T) {
	srv, _ := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /" + testPhoneID + "/messages": func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.Header.Get("Authorization"), "expired") {
				writeJSON(w, 401, map[string]any{"error": map[string]any{"message": "Error validating access token", "code": 190}})
				return
			}
			w.Header().Set("Retry-After", "7")
			writeJSON(w, 400, map[string]any{"error": map[string]any{"message": "Rate limit hit", "code": 130429}})
		},
	})
	send := func(token string) *APIError {
		m, _ := NewMeta(srv.Client(), srv.URL, testWABA, token)
		_, err := m.SendTemplate(context.Background(), testPhoneID, TemplateSend{ToNumber: "1", TemplateName: "x", Language: "en"})
		var api *APIError
		if !errors.As(err, &api) {
			t.Fatalf("error %v", err)
		}
		return api
	}
	if e := send("expired"); !e.Credential || e.Code != "190" {
		t.Errorf("expired token: %+v", e)
	}
	if e := send("ok"); !e.RateLimited || e.RetryAfter.Seconds() != 7 || e.Credential {
		t.Errorf("rate limit: %+v", e)
	}
}

func TestMetaTemplatesFollowPaging(t *testing.T) {
	var srvURL string
	srv, calls := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /" + testWABA + "/message_templates": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("after") == "" {
				writeJSON(w, 200, map[string]any{
					"data": []any{map[string]any{
						"id": "t1", "name": "order_shipped", "language": "id", "status": "APPROVED", "category": "UTILITY",
						"components": []any{
							map[string]any{"type": "HEADER", "format": "IMAGE"},
							map[string]any{"type": "BODY", "text": "Hi {{1}}, order {{2}} shipped."},
							map[string]any{"type": "FOOTER", "text": "Toko Budi"},
							map[string]any{"type": "BUTTONS", "buttons": []any{map[string]any{"type": "URL", "text": "Track"}}},
						},
					}},
					"paging": map[string]any{"next": srvURL + "/" + testWABA + "/message_templates?after=x"},
				})
				return
			}
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "t2", "name": "promo", "language": "en", "status": "PENDING", "category": "MARKETING",
				"components": []any{map[string]any{"type": "BODY", "text": "Sale"}}}}})
		},
	})
	srvURL = srv.URL
	m, _ := NewMeta(srv.Client(), srv.URL, testWABA, "tok")
	ts, err := m.Templates(context.Background())
	if err != nil || len(ts) != 2 || len(*calls) != 2 {
		t.Fatalf("Templates = %+v, %v after %d calls", ts, err, len(*calls))
	}
	t1 := ts[0]
	if t1.Variables != 2 || t1.Footer != "Toko Budi" || !strings.Contains(t1.Header, `"IMAGE"`) || !strings.Contains(t1.Buttons, "Track") {
		t.Errorf("t1 %+v", t1)
	}
}

func TestMetaPagingStaysOnMetasHost(t *testing.T) {
	srv, _ := fakeAPI(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /" + testWABA + "/message_templates": func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]any{"data": []any{}, "paging": map[string]any{"next": "https://evil.example/steal"}})
		},
	})
	m, _ := NewMeta(srv.Client(), srv.URL, testWABA, "tok")
	if _, err := m.Templates(context.Background()); err == nil {
		t.Fatal("followed a paging link to another host")
	}
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyMeta(t *testing.T) {
	body := []byte(`{"object":"whatsapp_business_account"}`)
	if !VerifyMeta("app-secret", sign("app-secret", body), body) {
		t.Error("a good signature was refused")
	}
	for name, sig := range map[string]string{
		"other secret": sign("other", body), "no prefix": strings.TrimPrefix(sign("app-secret", body), "sha256="),
		"empty": "", "not hex": "sha256=zz",
	} {
		if VerifyMeta("app-secret", sig, body) {
			t.Errorf("%s: accepted", name)
		}
	}
	if VerifyMeta("", sign("", body), body) {
		t.Error("an empty app secret checks nothing")
	}
}

func TestParseMeta(t *testing.T) {
	body := []byte(`{"object":"whatsapp_business_account","entry":[{"id":"` + testWABA + `","changes":[
	 {"field":"messages","value":{"messaging_product":"whatsapp",
	  "metadata":{"display_phone_number":"628112345678","phone_number_id":"` + testPhoneID + `"},
	  "contacts":[{"profile":{"name":"Budi"},"wa_id":"628110001"}],
	  "messages":[
	   {"from":"628110001","id":"wamid.IN1","timestamp":"1700000000","type":"text","text":{"body":"Halo"}},
	   {"from":"628110001","id":"wamid.IN2","timestamp":"1700000001","type":"image","image":{"id":"m1","caption":"struk"}},
	   {"from":"628110001","id":"wamid.IN3","timestamp":"1700000002","type":"interactive","interactive":{"type":"button_reply","button_reply":{"id":"b","title":"Ya"}}}
	  ]}},
	 {"field":"messages","value":{"metadata":{"phone_number_id":"` + testPhoneID + `"},
	  "statuses":[
	   {"id":"wamid.OUT1","status":"delivered","timestamp":"1700000003","recipient_id":"628110001"},
	   {"id":"wamid.OUT2","status":"failed","timestamp":"1700000004","recipient_id":"628110002",
	    "errors":[{"code":131026,"title":"Message undeliverable","error_data":{"details":"Receiver is incapable"}}]}
	  ]}},
	 {"field":"message_template_status_update","value":{"event":"APPROVED","message_template_id":594425479261596,
	  "message_template_name":"order_shipped","message_template_language":"id","reason":"NONE"}}
	]}]}`)
	in, err := ParseMeta(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Messages) != 3 || len(in.Statuses) != 2 || len(in.Templates) != 1 {
		t.Fatalf("parsed %+v", in)
	}
	m := in.Messages[0]
	if m.SenderID != testPhoneID || m.From != "628110001" || m.Name != "Budi" || m.Text != "Halo" || m.At.Unix() != 1700000000 {
		t.Errorf("text message %+v", m)
	}
	if m := in.Messages[1]; m.Type != TypeImage || m.Text != "struk" || m.MediaURL != "" {
		t.Errorf("image message %+v", m)
	}
	if m := in.Messages[2]; m.Type != TypeText || m.Text != "Ya" {
		t.Errorf("button reply %+v", m)
	}
	if s := in.Statuses[1]; s.Status != "failed" || !strings.HasPrefix(s.Error, "Not on WhatsApp") || !strings.Contains(s.Error, "Receiver is incapable") || s.Recipient != "628110002" {
		t.Errorf("failed status %+v", s)
	}
	if tu := in.Templates[0]; tu.ID != "594425479261596" || tu.Status != "APPROVED" || tu.Reason != "" {
		t.Errorf("template %+v", tu)
	}
	if in, err := ParseMeta([]byte(`{"object":"page","entry":[]}`)); err != nil || len(in.Messages) != 0 {
		t.Errorf("another object: %+v %v", in, err)
	}
}

func TestFailureReason(t *testing.T) {
	const missing = "Template not found: WhatsApp has no approved template with this name and language for this number. " +
		"It may have been deleted in Meta; create it again or choose another"
	cases := []struct {
		code int
		text string
		want string
	}{
		{131026, "Receiver is incapable", "Not on WhatsApp: this number cannot receive WhatsApp messages. Receiver is incapable (code 131026)"},
		{132001, "Template name does not exist in the translation", missing + ". Template name does not exist in the translation (code 132001)"},
		{0, "(#132001) Template name does not exist in the translation", missing + ". Template name does not exist in the translation (code 132001)"},
		{131000, "(#131000) Something went wrong", "Something went wrong (code 131000)"},
		{0, "Message undeliverable", "Message undeliverable"},
		{63003, "", "Not on WhatsApp: this number cannot receive WhatsApp messages (code 63003)"},
		{131047, "Re-engagement message", "Outside the 24-hour window: send an approved template instead. Re-engagement message (code 131047)"},
		{131000, "Something went wrong", "Something went wrong (code 131000)"},
		{0, "rate limited", "rate limited"},
	}
	for _, c := range cases {
		if got := FailureReason(c.code, c.text); got != c.want {
			t.Errorf("FailureReason(%d, %q) = %q, want %q", c.code, c.text, got, c.want)
		}
	}
}
