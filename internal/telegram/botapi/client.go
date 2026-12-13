// Package botapi is the part of the Telegram Bot API Panmail speaks: who the
// bot is, its webhook, sending a message with or without a file, and fetching
// a file someone sent.
//
// Every call's URL holds the bot token, so nothing here lets a URL reach an
// error: a transport error is rewritten without it, and an API error carries
// only what Telegram said.
package botapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// BaseURL is Telegram's Bot API.
const BaseURL = "https://api.telegram.org"

// MaxDownload is the largest file Telegram serves a bot.
const MaxDownload = 20 << 20

// maxResponse bounds an answer to a call: a message, a user or a webhook's
// state is a few kilobytes.
const maxResponse = 1 << 20

// tokenPattern is a bot token as @BotFather issues it: the bot's id, a
// colon and a secret.
var tokenPattern = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,100}$`)

// ValidToken reports whether s looks like a bot token.
func ValidToken(s string) bool { return tokenPattern.MatchString(s) }

// Client calls the Bot API as one bot.
type Client struct {
	http  *http.Client
	base  string
	token string
}

// New builds a client. base is BaseURL outside tests.
func New(h *http.Client, base, token string) (*Client, error) {
	token = strings.TrimSpace(token)
	if !ValidToken(token) {
		return nil, &ValidationError{Reason: "the bot token is the one @BotFather gave, such as 123456789:AAH...; it looks wrong"}
	}
	return &Client{http: h, base: strings.TrimRight(base, "/"), token: token}, nil
}

// ValidationError is a call the client refused to make: nothing was sent.
type ValidationError struct{ Reason string }

func (e *ValidationError) Error() string { return "telegram: " + e.Reason }

// APIError is Telegram refusing a call.
type APIError struct {
	// StatusCode is the HTTP status; Code is Telegram's error_code, which
	// is the same number in practice.
	StatusCode  int
	Code        int
	Description string
	// RetryAfter is how long flood control asks to wait.
	RetryAfter time.Duration
	// MigrateToChatID is a group's new id after it became a supergroup.
	MigrateToChatID int64
}

func (e *APIError) Error() string {
	if e.Description == "" {
		return fmt.Sprintf("telegram: HTTP %d", e.StatusCode)
	}
	return "telegram: " + e.Description
}

// Unauthorized reports a refused token.
func (e *APIError) Unauthorized() bool {
	return e.StatusCode == http.StatusUnauthorized || e.Code == 401
}

// TransportError is a call that failed on the way, with the URL (and so the
// token) taken out. Dial reports whether it failed before anything was
// sent.
type TransportError struct {
	Method string
	Dial   bool
	Err    error
}

func (e *TransportError) Error() string {
	return "telegram: " + e.Method + ": " + redact(e.Err.Error())
}

func (e *TransportError) Unwrap() error { return e.Err }

// redact removes anything shaped like a bot token from s.
func redact(s string) string {
	return tokenInText.ReplaceAllString(s, "bot<token>")
}

var tokenInText = regexp.MustCompile(`bot[0-9]{3,20}:[A-Za-z0-9_-]{20,100}`)

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter      int   `json:"retry_after"`
		MigrateToChatID int64 `json:"migrate_to_chat_id"`
	} `json:"parameters"`
}

// call posts one method. body is JSON, or a multipart form when contentType
// says so.
func (c *Client) call(ctx context.Context, method string, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, body)
	if err != nil {
		return &ValidationError{Reason: redact(err.Error())}
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return &TransportError{Method: method, Err: errors.New("the answer was cut off: " + redact(err.Error()))}
	}
	if len(raw) > maxResponse {
		return &TransportError{Method: method, Err: errors.New("the answer was larger than expected")}
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil || (!env.OK && env.ErrorCode == 0 && resp.StatusCode < 300) {
		if resp.StatusCode >= 300 {
			return &APIError{StatusCode: resp.StatusCode, Code: resp.StatusCode, RetryAfter: retryAfterHeader(resp.Header)}
		}
		return &TransportError{Method: method, Err: errors.New("the answer was not the Bot API's")}
	}
	if !env.OK {
		e := &APIError{StatusCode: resp.StatusCode, Code: env.ErrorCode, Description: env.Description}
		if e.Code == 0 {
			e.Code = resp.StatusCode
		}
		if env.Parameters != nil {
			e.RetryAfter = time.Duration(env.Parameters.RetryAfter) * time.Second
			e.MigrateToChatID = env.Parameters.MigrateToChatID
		}
		if e.RetryAfter == 0 {
			e.RetryAfter = retryAfterHeader(resp.Header)
		}
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return &TransportError{Method: method, Err: errors.New("the answer did not read: " + err.Error())}
	}
	return nil
}

func retryAfterHeader(h http.Header) time.Duration {
	if n, err := strconv.Atoi(h.Get("Retry-After")); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

// transportError strips the URL from a client error and records whether the
// request could have left: a failed lookup or dial means it did not.
func transportError(method string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return &TransportError{Method: method, Dial: dialed(err), Err: err}
}

func (c *Client) callJSON(ctx context.Context, method string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return &ValidationError{Reason: err.Error()}
	}
	return c.call(ctx, method, "application/json", bytes.NewReader(b), out)
}

// GetMe is the bot itself, and the way a token is checked.
func (c *Client) GetMe(ctx context.Context) (*User, error) {
	var u User
	if err := c.callJSON(ctx, "getMe", struct{}{}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// WebhookParams set a webhook.
type WebhookParams struct {
	URL                string   `json:"url"`
	SecretToken        string   `json:"secret_token,omitempty"`
	AllowedUpdates     []string `json:"allowed_updates,omitempty"`
	DropPendingUpdates bool     `json:"drop_pending_updates,omitempty"`
	MaxConnections     int      `json:"max_connections,omitempty"`
}

// SetWebhook points the bot's updates at a URL.
func (c *Client) SetWebhook(ctx context.Context, p WebhookParams) error {
	return c.callJSON(ctx, "setWebhook", p, nil)
}

// DeleteWebhook removes the bot's webhook.
func (c *Client) DeleteWebhook(ctx context.Context, dropPending bool) error {
	return c.callJSON(ctx, "deleteWebhook", map[string]bool{"drop_pending_updates": dropPending}, nil)
}

// GetWebhookInfo reads the bot's webhook.
func (c *Client) GetWebhookInfo(ctx context.Context) (*WebhookInfo, error) {
	var w WebhookInfo
	if err := c.callJSON(ctx, "getWebhookInfo", struct{}{}, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// GetFile asks where a file is.
func (c *Client) GetFile(ctx context.Context, fileID string) (*File, error) {
	var f File
	if err := c.callJSON(ctx, "getFile", map[string]string{"file_id": fileID}, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Download fetches a file getFile located, up to limit bytes.
func (c *Client) Download(ctx context.Context, filePath string, limit int64) ([]byte, string, error) {
	if filePath == "" || strings.Contains(filePath, "..") || strings.HasPrefix(filePath, "/") {
		return nil, "", &ValidationError{Reason: "Telegram gave no path for the file"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+"/"+filePath, nil)
	if err != nil {
		return nil, "", &ValidationError{Reason: redact(err.Error())}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", transportError("download", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", &APIError{StatusCode: resp.StatusCode, Code: resp.StatusCode, Description: "the file could not be fetched"}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", &TransportError{Method: "download", Err: errors.New(redact(err.Error()))}
	}
	if int64(len(b)) > limit {
		return nil, "", &ValidationError{Reason: fmt.Sprintf("the file is larger than %d MB", limit>>20)}
	}
	return b, resp.Header.Get("Content-Type"), nil
}

// Button is an inline button: a link, or data sent back when pressed.
type Button struct {
	Text         string `json:"text"`
	URL          string `json:"url,omitempty"`
	CallbackData string `json:"callback_data,omitempty"`
}

// Upload is a file sent with the message itself.
type Upload struct {
	Name        string
	ContentType string
	Content     []byte
}

// Outgoing is one message to one chat.
type Outgoing struct {
	ChatID string
	// Type is text, photo, document, video, audio, voice or animation.
	Type string
	// Text is the message, or a file's caption.
	Text string
	// ParseMode is "", "HTML" or "MarkdownV2".
	ParseMode string
	// The file: Telegram's id for one it has, a URL it fetches, or the
	// bytes. One of the three for a file type.
	FileID    string
	FileURL   string
	Upload    *Upload
	Buttons   [][]Button
	Silent    bool
	Protect   bool
	NoPreview bool
	ReplyTo   int64
}

// methods are the send method and the field naming the file, per type.
var methods = map[string][2]string{
	"text":      {"sendMessage", ""},
	"photo":     {"sendPhoto", "photo"},
	"document":  {"sendDocument", "document"},
	"video":     {"sendVideo", "video"},
	"audio":     {"sendAudio", "audio"},
	"voice":     {"sendVoice", "voice"},
	"animation": {"sendAnimation", "animation"},
}

// Types are the types Send takes.
var Types = []string{"text", "photo", "document", "video", "audio", "voice", "animation"}

// Send posts one message and returns it as it landed in the chat.
func (c *Client) Send(ctx context.Context, o Outgoing) (*Message, error) {
	m, ok := methods[o.Type]
	if !ok {
		return nil, &ValidationError{Reason: "unknown message type " + strconv.Quote(o.Type)}
	}
	if strings.TrimSpace(o.ChatID) == "" {
		return nil, &ValidationError{Reason: "a chat id is required"}
	}
	fields := map[string]any{"chat_id": o.ChatID}
	textField := "caption"
	if o.Type == "text" {
		textField = "text"
		if o.NoPreview {
			fields["link_preview_options"] = map[string]bool{"is_disabled": true}
		}
	}
	if o.Text != "" {
		fields[textField] = o.Text
	}
	if o.ParseMode != "" {
		fields["parse_mode"] = o.ParseMode
	}
	if o.Silent {
		fields["disable_notification"] = true
	}
	if o.Protect {
		fields["protect_content"] = true
	}
	if o.ReplyTo != 0 {
		fields["reply_parameters"] = map[string]any{"message_id": o.ReplyTo, "allow_sending_without_reply": true}
	}
	if len(o.Buttons) > 0 {
		fields["reply_markup"] = map[string]any{"inline_keyboard": o.Buttons}
	}
	var out Message
	if m[1] == "" {
		return &out, c.callJSON(ctx, m[0], fields, &out)
	}
	switch {
	case o.FileID != "":
		fields[m[1]] = o.FileID
	case o.FileURL != "":
		fields[m[1]] = o.FileURL
	case o.Upload != nil:
		ct, body, err := multipartBody(fields, m[1], o.Upload)
		if err != nil {
			return nil, err
		}
		return &out, c.call(ctx, m[0], ct, body, &out)
	default:
		return nil, &ValidationError{Reason: "a " + o.Type + " needs a file"}
	}
	return &out, c.callJSON(ctx, m[0], fields, &out)
}

// multipartBody is a send with its file attached. Fields that are not
// strings go as JSON, which is how the Bot API reads them in a form.
func multipartBody(fields map[string]any, fileField string, u *Upload) (string, io.Reader, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		s, ok := v.(string)
		if !ok {
			b, err := json.Marshal(v)
			if err != nil {
				return "", nil, &ValidationError{Reason: err.Error()}
			}
			s = string(b)
		}
		if err := w.WriteField(k, s); err != nil {
			return "", nil, &ValidationError{Reason: err.Error()}
		}
	}
	h := make(textproto.MIMEHeader)
	name := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "").Replace(u.Name)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fileField, name))
	h.Set("Content-Type", cmpOr(u.ContentType, "application/octet-stream"))
	part, err := w.CreatePart(h)
	if err != nil {
		return "", nil, &ValidationError{Reason: err.Error()}
	}
	if _, err := part.Write(u.Content); err != nil {
		return "", nil, &ValidationError{Reason: err.Error()}
	}
	if err := w.Close(); err != nil {
		return "", nil, &ValidationError{Reason: err.Error()}
	}
	return w.FormDataContentType(), &buf, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// dialed reports a transport error from before the request could have
// reached Telegram: a failed lookup or connection.
func dialed(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}
