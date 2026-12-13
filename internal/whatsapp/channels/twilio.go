package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Twilio's APIs: messages on the 2010 REST API, templates on Content.
const (
	TwilioBaseURL        = "https://api.twilio.com"
	TwilioContentBaseURL = "https://content.twilio.com"
)

// maxTwilioPages bounds a template listing: 100 a page.
const maxTwilioPages = 50

// Twilio is a Twilio account sending WhatsApp from one of its senders.
type Twilio struct {
	http    *http.Client
	base    string
	content string
	sid     string
	token   string
}

// NewTwilio builds a driver for the account accountSID. base and content are
// TwilioBaseURL and TwilioContentBaseURL outside tests.
func NewTwilio(h *http.Client, base, content, accountSID, authToken string) (*Twilio, error) {
	accountSID, authToken = strings.TrimSpace(accountSID), strings.TrimSpace(authToken)
	if !twilioSID(accountSID, "AC") {
		return nil, refuse("the Account SID starts with AC, followed by 32 letters and digits")
	}
	if authToken == "" || strings.ContainsAny(authToken, " \r\n") {
		return nil, refuse("the auth token is required")
	}
	return &Twilio{
		http: h, base: strings.TrimRight(base, "/"), content: strings.TrimRight(content, "/"),
		sid: accountSID, token: authToken,
	}, nil
}

func twilioSID(s, prefix string) bool {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || len(rest) != 32 {
		return false
	}
	for _, r := range rest {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

type twilioErrorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func twilioError(resp *http.Response, body []byte) error {
	e := &APIError{API: "Twilio", StatusCode: resp.StatusCode, RetryAfter: retryAfter(resp.Header)}
	var b twilioErrorBody
	if json.Unmarshal(body, &b) == nil {
		e.Message = b.Message
		if b.Code != 0 {
			e.Code = strconv.Itoa(b.Code)
		}
		// 20003 is "authenticate": a wrong SID or token.
		e.Credential = b.Code == 20003
		e.RateLimited = b.Code == 20429
	}
	if resp.StatusCode == http.StatusUnauthorized {
		e.Credential = true
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		e.RateLimited = true
	}
	return e
}

// do makes one call. target is a full URL on one of the account's two
// hosts. form and in are the body: a form for the REST API, JSON for
// Content.
func (t *Twilio) do(ctx context.Context, method, target string, form url.Values, in, out any) error {
	var body io.Reader
	ctype := ""
	switch {
	case form != nil:
		body, ctype = strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"
	case in != nil:
		b, err := json.Marshal(in)
		if err != nil {
			return refuse("twilio: %v", err)
		}
		body, ctype = bytes.NewReader(b), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return refuse("twilio: %v", err)
	}
	req.SetBasicAuth(t.sid, t.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "panmail")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("twilio: reading the response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return twilioError(resp, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("twilio: unreadable response: %w", err)
	}
	return nil
}

// Numbers: Twilio has no listing of WhatsApp senders on this API.
func (t *Twilio) Numbers(context.Context) ([]Number, error) { return nil, ErrCannotList }

// LookUp checks the credentials against the account, and the number's
// shape: Twilio says whether the number is a WhatsApp sender only when a
// message goes from it.
func (t *Twilio) LookUp(ctx context.Context, senderID string) (Number, error) {
	n := digits(senderID)
	if len(n) < 8 || len(n) > 15 || strings.TrimSpace(senderID) == "" {
		return Number{}, refuse("the WhatsApp sender is the number in international format, such as +14155238886")
	}
	var acct struct {
		FriendlyName string `json:"friendly_name"`
		Status       string `json:"status"`
	}
	if err := t.do(ctx, http.MethodGet, t.base+"/2010-04-01/Accounts/"+t.sid+".json", nil, nil, &acct); err != nil {
		return Number{}, err
	}
	if acct.Status != "" && acct.Status != "active" {
		return Number{}, refuse("the Twilio account is %s", acct.Status)
	}
	return Number{SenderID: n, PhoneNumber: n, AccountName: acct.FriendlyName}, nil
}

type twilioMessage struct {
	SID          string `json:"sid"`
	Status       string `json:"status"`
	ErrorCode    *int   `json:"error_code"`
	ErrorMessage string `json:"error_message"`
}

func (t *Twilio) send(ctx context.Context, form url.Values) (Sent, error) {
	var m twilioMessage
	if err := t.do(ctx, http.MethodPost, t.base+"/2010-04-01/Accounts/"+t.sid+"/Messages.json", form, nil, &m); err != nil {
		return Sent{}, err
	}
	if m.SID == "" {
		return Sent{}, errors.New("twilio: the answer named no message")
	}
	return Sent{ID: m.SID}, nil
}

func twilioAddress(number string) string { return "whatsapp:+" + digits(number) }

func (t *Twilio) SendTemplate(ctx context.Context, senderID string, s TemplateSend) (Sent, error) {
	if !twilioSID(s.TemplateID, "HX") {
		return Sent{}, refuse("Twilio sends a template by its Content SID (HX…), and this one has none")
	}
	if s.Header != nil && len(s.Header.Params) > 0 {
		return Sent{}, refuse("Twilio templates here take body variables only, not header parameters")
	}
	if len(s.Buttons) > 0 {
		return Sent{}, refuse("Twilio templates here take body variables only, not button values")
	}
	form := url.Values{"From": {twilioAddress(senderID)}, "To": {twilioAddress(s.ToNumber)}, "ContentSid": {s.TemplateID}}
	if len(s.Values) > 0 {
		vars := make(map[string]string, len(s.Values))
		for i, v := range s.Values {
			vars[strconv.Itoa(i+1)] = v
		}
		b, _ := json.Marshal(vars)
		form.Set("ContentVariables", string(b))
	}
	if s.StatusURL != "" {
		form.Set("StatusCallback", s.StatusURL)
	}
	return t.send(ctx, form)
}

// maxTwilioBody is Twilio's limit on a message body.
const maxTwilioBody = 1600

func (t *Twilio) Reply(ctx context.Context, senderID string, r Reply) (Sent, error) {
	form := url.Values{"From": {twilioAddress(senderID)}, "To": {twilioAddress(r.ToNumber)}}
	if len([]rune(r.Text)) > maxTwilioBody {
		return Sent{}, refuse("Twilio takes at most %d characters in a message", maxTwilioBody)
	}
	if r.Text != "" {
		form.Set("Body", r.Text)
	}
	switch r.Type {
	case TypeText:
	case TypeImage, TypeVideo, TypeDocument, TypeAudio:
		form.Set("MediaUrl", r.MediaURL)
	default:
		return Sent{}, refuse("Twilio does not send %q messages", r.Type)
	}
	if r.StatusURL != "" {
		form.Set("StatusCallback", r.StatusURL)
	}
	s, err := t.send(ctx, form)
	s.URL = r.MediaURL
	return s, err
}

type twilioContent struct {
	SID          string                     `json:"sid"`
	FriendlyName string                     `json:"friendly_name"`
	Language     string                     `json:"language"`
	Types        map[string]json.RawMessage `json:"types"`
	Approval     *struct {
		Name            string `json:"name"`
		Category        string `json:"category"`
		Status          string `json:"status"`
		RejectionReason string `json:"rejection_reason"`
	} `json:"approval_requests"`
}

// TwilioTemplate reads a Content template and its WhatsApp approval.
func TwilioTemplate(c twilioContent) Template {
	out := Template{ID: c.SID, Name: c.FriendlyName, Language: c.Language, Status: "UNSUBMITTED"}
	if a := c.Approval; a != nil {
		if a.Name != "" {
			out.Name = a.Name
		}
		out.Category = strings.ToUpper(a.Category)
		if a.Status != "" {
			out.Status = strings.ToUpper(a.Status)
		}
	}
	// The body is the text of whichever type the content has, the plain
	// one first.
	for _, typ := range []string{"twilio/text", "twilio/media", "twilio/quick-reply", "twilio/call-to-action", "twilio/list-picker"} {
		raw, ok := c.Types[typ]
		if !ok {
			continue
		}
		var v struct {
			Body string `json:"body"`
		}
		if json.Unmarshal(raw, &v) == nil && v.Body != "" {
			out.Body = v.Body
			break
		}
	}
	out.Variables = Placeholders(out.Body)
	return out
}

func (t *Twilio) Templates(ctx context.Context) ([]Template, error) {
	var out []Template
	next := t.content + "/v1/ContentAndApprovals?PageSize=100"
	for range maxTwilioPages {
		var page struct {
			Contents []twilioContent `json:"contents"`
			Meta     struct {
				NextPageURL string `json:"next_page_url"`
			} `json:"meta"`
		}
		if err := t.do(ctx, http.MethodGet, next, nil, nil, &page); err != nil {
			return nil, err
		}
		for _, c := range page.Contents {
			if c.SID != "" {
				out = append(out, TwilioTemplate(c))
			}
		}
		if page.Meta.NextPageURL == "" {
			return out, nil
		}
		nu, err := url.Parse(page.Meta.NextPageURL)
		cu, _ := url.Parse(t.content)
		if err != nil || cu == nil || nu.Host != cu.Host {
			return nil, errors.New("twilio: a paging link pointed off Twilio's API")
		}
		next = page.Meta.NextPageURL
	}
	return out, nil
}

// CreateTemplate adds a text template to Content and submits it to WhatsApp
// for review. A template made but not submitted lists as UNSUBMITTED, and
// creating it again makes a second one, so a failed submission says so.
func (t *Twilio) CreateTemplate(ctx context.Context, n NewTemplate) error {
	if n.HeaderText != "" || n.Footer != "" {
		return refuse("Twilio text templates have a body only; leave the header and footer empty")
	}
	content := map[string]any{
		"friendly_name": n.Name, "language": n.Language,
		"types": map[string]any{"twilio/text": map[string]string{"body": n.Body}},
	}
	if len(n.BodyExamples) > 0 {
		vars := make(map[string]string, len(n.BodyExamples))
		for i, v := range n.BodyExamples {
			vars[strconv.Itoa(i+1)] = v
		}
		content["variables"] = vars
	}
	var made struct {
		SID string `json:"sid"`
	}
	if err := t.do(ctx, http.MethodPost, t.content+"/v1/Content", nil, content, &made); err != nil {
		return err
	}
	if made.SID == "" {
		return errors.New("twilio: the answer named no template")
	}
	err := t.do(ctx, http.MethodPost, t.content+"/v1/Content/"+made.SID+"/ApprovalRequests/whatsapp", nil,
		map[string]string{"name": n.Name, "category": n.Category}, nil)
	if err != nil {
		return fmt.Errorf("template %s was made but not submitted for review; submit it in Twilio's console: %w", made.SID, err)
	}
	return nil
}
