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

// MetaGraphVersion is the Graph API version Panmail speaks. Meta supports a
// version for about two years after the next one ships.
const MetaGraphVersion = "v26.0"

// MetaBaseURL is Meta's Graph API.
const MetaBaseURL = "https://graph.facebook.com/" + MetaGraphVersion

// maxMetaPages bounds a template listing: 100 a page.
const maxMetaPages = 50

// Meta is a WhatsApp Business Account on Meta's Cloud API, with a system
// user's access token.
type Meta struct {
	http    *http.Client
	base    string
	token   string
	account string
}

// NewMeta builds a driver for the business account accountID. base is
// MetaBaseURL outside tests.
func NewMeta(h *http.Client, base, accountID, token string) (*Meta, error) {
	accountID, token = strings.TrimSpace(accountID), strings.TrimSpace(token)
	if !numeric(accountID) {
		return nil, refuse("the WhatsApp Business Account id is the number Meta shows for the account, digits only")
	}
	if token == "" || strings.ContainsAny(token, " \r\n") {
		return nil, refuse("the access token is required")
	}
	return &Meta{http: h, base: strings.TrimRight(base, "/"), token: token, account: accountID}, nil
}

func numeric(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type metaErrorBody struct {
	Error struct {
		Message     string `json:"message"`
		Type        string `json:"type"`
		Code        int    `json:"code"`
		Subcode     int    `json:"error_subcode"`
		UserMessage string `json:"error_user_msg"`
		ErrorData   any    `json:"error_data"`
		FBTraceID   string `json:"fbtrace_id"`
		IsTransient bool   `json:"is_transient"`
	} `json:"error"`
}

// metaRateCodes are Meta's "slow down" codes: application, user and
// business-use-case throttles, and WhatsApp's own rate and pair limits.
var metaRateCodes = map[int]bool{4: true, 17: true, 32: true, 613: true, 80007: true, 130429: true, 131048: true, 131056: true}

func metaError(resp *http.Response, body []byte) error {
	e := &APIError{API: "Meta", StatusCode: resp.StatusCode, RetryAfter: retryAfter(resp.Header)}
	var b metaErrorBody
	if json.Unmarshal(body, &b) == nil && (b.Error.Message != "" || b.Error.Code != 0) {
		e.Message = b.Error.Message
		if b.Error.UserMessage != "" {
			e.Message = b.Error.UserMessage
		}
		if b.Error.Code != 0 {
			e.Code = strconv.Itoa(b.Error.Code)
		}
		// 190 is an access token that is invalid or expired.
		e.Credential = b.Error.Code == 190
		e.RateLimited = metaRateCodes[b.Error.Code]
	}
	if resp.StatusCode == http.StatusUnauthorized {
		e.Credential = true
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		e.RateLimited = true
	}
	return e
}

// do makes one Graph call. path is relative to the version, or an absolute
// paging URL Meta gave, which must be on the same host.
func (m *Meta) do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	target := m.base + path
	if strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		pu, err := url.Parse(path)
		bu, _ := url.Parse(m.base)
		if err != nil || bu == nil || pu.Host != bu.Host {
			return errors.New("meta: a paging link pointed off Meta's API")
		}
		target = path
	} else if len(q) > 0 {
		target += "?" + q.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return refuse("meta: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return refuse("meta: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "panmail")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("meta: reading the response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return metaError(resp, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("meta: unreadable response: %w", err)
	}
	return nil
}

type metaPhone struct {
	ID                 string `json:"id"`
	DisplayPhoneNumber string `json:"display_phone_number"`
	VerifiedName       string `json:"verified_name"`
}

func (p metaPhone) number() Number {
	return Number{SenderID: p.ID, PhoneNumber: digits(p.DisplayPhoneNumber), AccountName: p.VerifiedName, Cloud: true}
}

func (m *Meta) Numbers(ctx context.Context) ([]Number, error) {
	var out struct {
		Data []metaPhone `json:"data"`
	}
	q := url.Values{"fields": {"id,display_phone_number,verified_name"}, "limit": {"100"}}
	if err := m.do(ctx, http.MethodGet, "/"+m.account+"/phone_numbers", q, nil, &out); err != nil {
		return nil, err
	}
	ns := make([]Number, len(out.Data))
	for i, p := range out.Data {
		ns[i] = p.number()
	}
	return ns, nil
}

// LookUp reads the number among the account's own, so a phone number id of
// some other account is refused rather than sent from.
func (m *Meta) LookUp(ctx context.Context, senderID string) (Number, error) {
	senderID = strings.TrimSpace(senderID)
	if !numeric(senderID) {
		return Number{}, refuse("the phone number id is the number Meta shows for the phone number, digits only")
	}
	ns, err := m.Numbers(ctx)
	if err != nil {
		return Number{}, err
	}
	for _, n := range ns {
		if n.SenderID == senderID {
			return n, nil
		}
	}
	return Number{}, refuse("phone number id %s is not a number of WhatsApp Business Account %s", senderID, m.account)
}

type metaParam struct {
	Type     string     `json:"type"`
	Text     string     `json:"text,omitempty"`
	Payload  string     `json:"payload,omitempty"`
	Image    *metaMedia `json:"image,omitempty"`
	Video    *metaMedia `json:"video,omitempty"`
	Document *metaMedia `json:"document,omitempty"`
}

type metaMedia struct {
	Link     string `json:"link"`
	Filename string `json:"filename,omitempty"`
	Caption  string `json:"caption,omitempty"`
}

type metaComponent struct {
	Type       string      `json:"type"`
	SubType    string      `json:"sub_type,omitempty"`
	Index      string      `json:"index,omitempty"`
	Parameters []metaParam `json:"parameters"`
}

// metaComponents builds a template send's components.
func metaComponents(s TemplateSend) ([]metaComponent, error) {
	var out []metaComponent
	if h := s.Header; h != nil && len(h.Params) > 0 {
		c := metaComponent{Type: "header"}
		media := &metaMedia{Link: h.Value("url"), Filename: h.Value("filename")}
		switch strings.ToUpper(h.Format) {
		case "IMAGE":
			media.Filename = ""
			c.Parameters = []metaParam{{Type: "image", Image: media}}
		case "VIDEO":
			media.Filename = ""
			c.Parameters = []metaParam{{Type: "video", Video: media}}
		case "DOCUMENT":
			c.Parameters = []metaParam{{Type: "document", Document: media}}
		case "TEXT":
			c.Parameters = []metaParam{{Type: "text", Text: h.Value("text")}}
		default:
			return nil, refuse("header format %q is not one Meta takes", h.Format)
		}
		out = append(out, c)
	}
	if len(s.Values) > 0 {
		c := metaComponent{Type: "body", Parameters: make([]metaParam, len(s.Values))}
		for i, v := range s.Values {
			c.Parameters[i] = metaParam{Type: "text", Text: v}
		}
		out = append(out, c)
	}
	for _, b := range s.Buttons {
		c := metaComponent{Type: "button", Index: b.Index}
		switch strings.ToLower(b.Type) {
		case "url":
			c.SubType = "url"
			c.Parameters = []metaParam{{Type: "text", Text: b.Value}}
		case "quick_reply":
			c.SubType = "quick_reply"
			c.Parameters = []metaParam{{Type: "payload", Payload: b.Value}}
		default:
			return nil, refuse("button type %q is not one Meta takes; use url or quick_reply", b.Type)
		}
		out = append(out, c)
	}
	return out, nil
}

type metaSendResponse struct {
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
}

func (r metaSendResponse) sent() (Sent, error) {
	if len(r.Messages) == 0 || r.Messages[0].ID == "" {
		// It answered 200 without an id: the message may well have gone.
		return Sent{}, errors.New("meta: the answer named no message")
	}
	return Sent{ID: r.Messages[0].ID}, nil
}

func (m *Meta) SendTemplate(ctx context.Context, senderID string, s TemplateSend) (Sent, error) {
	if s.TemplateName == "" {
		return Sent{}, refuse("Meta sends a template by its name, and this one has none")
	}
	comps, err := metaComponents(s)
	if err != nil {
		return Sent{}, err
	}
	tpl := map[string]any{"name": s.TemplateName, "language": map[string]string{"code": s.Language}}
	if len(comps) > 0 {
		tpl["components"] = comps
	}
	var out metaSendResponse
	if err := m.do(ctx, http.MethodPost, "/"+senderID+"/messages", nil, map[string]any{
		"messaging_product": "whatsapp", "recipient_type": "individual",
		"to": s.ToNumber, "type": "template", "template": tpl,
	}, &out); err != nil {
		return Sent{}, err
	}
	return out.sent()
}

func (m *Meta) Reply(ctx context.Context, senderID string, r Reply) (Sent, error) {
	msg := map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": r.ToNumber, "type": r.Type}
	switch r.Type {
	case TypeText:
		msg["text"] = map[string]any{"body": r.Text, "preview_url": false}
	case TypeImage, TypeVideo, TypeDocument:
		msg[r.Type] = metaMedia{Link: r.MediaURL, Caption: r.Text}
	case TypeAudio:
		msg[r.Type] = metaMedia{Link: r.MediaURL}
	default:
		return Sent{}, refuse("Meta does not send %q messages", r.Type)
	}
	var out metaSendResponse
	if err := m.do(ctx, http.MethodPost, "/"+senderID+"/messages", nil, msg, &out); err != nil {
		return Sent{}, err
	}
	s, err := out.sent()
	s.URL = r.MediaURL
	return s, err
}

type metaTemplate struct {
	ID         string                       `json:"id"`
	Name       string                       `json:"name"`
	Language   string                       `json:"language"`
	Status     string                       `json:"status"`
	Category   string                       `json:"category"`
	Components []map[string]json.RawMessage `json:"components"`
}

// MetaTemplate reads a template as Meta lists it.
func MetaTemplate(t metaTemplate) Template {
	out := Template{
		ID: t.ID, Name: t.Name, Language: t.Language,
		Category: strings.ToUpper(t.Category), Status: strings.ToUpper(t.Status),
	}
	for _, c := range t.Components {
		var typ, text string
		_ = json.Unmarshal(c["type"], &typ)
		_ = json.Unmarshal(c["text"], &text)
		switch strings.ToUpper(typ) {
		case "BODY":
			out.Body = text
		case "HEADER":
			b, _ := json.Marshal(c)
			out.Header = string(b)
		case "FOOTER":
			out.Footer = text
		case "BUTTONS":
			out.Buttons = rawJSON(c["buttons"])
		}
	}
	out.Variables = Placeholders(out.Body)
	return out
}

func (m *Meta) Templates(ctx context.Context) ([]Template, error) {
	var out []Template
	path := "/" + m.account + "/message_templates"
	q := url.Values{"fields": {"id,name,language,status,category,components"}, "limit": {"100"}}
	for range maxMetaPages {
		var page struct {
			Data   []metaTemplate `json:"data"`
			Paging struct {
				Next string `json:"next"`
			} `json:"paging"`
		}
		if err := m.do(ctx, http.MethodGet, path, q, nil, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Data {
			if t.ID != "" {
				out = append(out, MetaTemplate(t))
			}
		}
		if page.Paging.Next == "" {
			return out, nil
		}
		path, q = page.Paging.Next, nil
	}
	return out, nil
}

func (m *Meta) CreateTemplate(ctx context.Context, n NewTemplate) error {
	body := map[string]any{"type": "BODY", "text": n.Body}
	if len(n.BodyExamples) > 0 {
		body["example"] = map[string]any{"body_text": [][]string{n.BodyExamples}}
	}
	comps := []map[string]any{}
	if n.HeaderText != "" {
		comps = append(comps, map[string]any{"type": "HEADER", "format": "TEXT", "text": n.HeaderText})
	}
	comps = append(comps, body)
	if n.Footer != "" {
		comps = append(comps, map[string]any{"type": "FOOTER", "text": n.Footer})
	}
	return m.do(ctx, http.MethodPost, "/"+m.account+"/message_templates", nil, map[string]any{
		"name": n.Name, "language": n.Language, "category": n.Category, "components": comps,
	}, nil)
}
