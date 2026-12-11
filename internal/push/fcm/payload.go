package fcm

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gsoultan/panmail/internal/push/entities"
)

// MaxMessageBytes is FCM's limit on a message.
const MaxMessageBytes = 4096

// MaxDevices is how many devices one send may name.
const MaxDevices = 500

// Content is a push as the caller describes it, before it is FCM JSON.
type Content struct {
	Title, Body, ImageURL string
	Sound, ChannelID      string
	Data                  map[string]string
	Attachments           []Attachment
	CollapseKey           string
	TTLSeconds            int
	// AndroidPriority is "high" or "normal".
	AndroidPriority string
}

// Attachment is a link the app fetches.
type Attachment struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	MimeType string `json:"mime_type,omitempty"`
	Size     int64  `json:"size_bytes,omitempty"`
}

// Errors a payload is refused with before FCM is called. Each says what to
// change.
var (
	ErrEmptyMessage   = errors.New("a push needs a title, a body or data")
	ErrTooLarge       = fmt.Errorf("the push is over FCM's %d-byte limit", MaxMessageBytes)
	ErrSoundNotName   = errors.New("sound must be the name of a sound bundled in the app, or \"default\" — not a URL or a path")
	ErrImageNotHTTPS  = errors.New("image_url must be an https URL")
	ErrAttachmentURL  = errors.New("every attachment needs an https url")
	ErrReservedData   = errors.New("data cannot use the key \"attachments\" when attachments are given")
	ErrDataKey        = errors.New("data keys must not be empty or start with \"google.\" or \"gcm.\", and \"from\", \"notification\" and \"message_type\" are reserved by FCM")
	ErrBadPriority    = errors.New("android_priority must be \"high\" or \"normal\"")
	ErrTTLRange       = errors.New("ttl_seconds must be between 0 and 2419200 (four weeks)")
	ErrBadToken       = errors.New("a device token may contain only letters, digits, '-', '_' and ':', and be at most 512 characters")
	ErrBadTopic       = errors.New("a topic may contain only letters, digits and -_.~%, and be at most 900 characters")
	ErrBadCondition   = errors.New("a condition must be at most 1024 characters of valid UTF-8")
	ErrInvalidUTF8    = errors.New("the push contains text that is not valid UTF-8")
	ErrTooManyDevices = fmt.Errorf("a send may name at most %d devices", MaxDevices)
)

var (
	soundName = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)
	topicName = regexp.MustCompile(`^[A-Za-z0-9\-_.~%]{1,900}$`)
)

// maxTokenLen bounds a token. FCM's are about 160 characters.
const maxTokenLen = 512

// ValidToken reports whether s can be an FCM registration token. The check is
// also what makes splicing a token into JSON safe without escaping it.
func ValidToken(s string) bool {
	if len(s) == 0 || len(s) > maxTokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':') {
			return false
		}
	}
	return true
}

// ValidateTarget checks one target of the given kind.
func ValidateTarget(kind entities.TargetKind, s string) error {
	switch kind {
	case entities.TargetToken:
		if !ValidToken(s) {
			return ErrBadToken
		}
	case entities.TargetTopic:
		if !topicName.MatchString(strings.TrimPrefix(s, "/topics/")) {
			return ErrBadTopic
		}
	case entities.TargetCondition:
		if s == "" || len(s) > 1024 || !utf8.ValidString(s) {
			return ErrBadCondition
		}
	}
	return nil
}

// reservedDataKey reports keys FCM refuses in data.
func reservedDataKey(k string) bool {
	switch k {
	case "", "from", "notification", "message_type":
		return true
	}
	return strings.HasPrefix(k, "google.") || strings.HasPrefix(k, "gcm.")
}

// The FCM v1 message, as JSON. Only the fields panmail sets; omitempty keeps
// the payload small, which is the 4 KB that matters.
type wireMessage struct {
	Notification *wireNotification `json:"notification,omitempty"`
	Data         map[string]string `json:"data,omitempty"`
	Android      *wireAndroid      `json:"android,omitempty"`
	APNS         *wireAPNS         `json:"apns,omitempty"`
	Webpush      *wireWebpush      `json:"webpush,omitempty"`
}

type wireNotification struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
	Image string `json:"image,omitempty"`
}

type wireAndroid struct {
	Priority     string                   `json:"priority,omitempty"`
	TTL          string                   `json:"ttl,omitempty"`
	CollapseKey  string                   `json:"collapse_key,omitempty"`
	Notification *wireAndroidNotification `json:"notification,omitempty"`
}

type wireAndroidNotification struct {
	Sound     string `json:"sound,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
}

type wireAPNS struct {
	Headers    map[string]string `json:"headers,omitempty"`
	Payload    *wireAPNSPayload  `json:"payload,omitempty"`
	FCMOptions *wireImageOption  `json:"fcm_options,omitempty"`
}

type wireAPNSPayload struct {
	APS wireAPS `json:"aps"`
}

type wireAPS struct {
	Sound          string `json:"sound,omitempty"`
	MutableContent int    `json:"mutable-content,omitempty"`
}

type wireImageOption struct {
	Image string `json:"image,omitempty"`
}

type wireWebpush struct {
	Headers      map[string]string `json:"headers,omitempty"`
	Notification *wireImageOption  `json:"notification,omitempty"`
}

// Build validates c and renders the FCM message object for it, without a
// target. It runs once per message, however many devices the message goes
// to, so it is free to allocate; the per-device work is Template.Append.
func Build(c Content) ([]byte, error) {
	for _, s := range []string{c.Title, c.Body, c.ImageURL, c.Sound, c.ChannelID, c.CollapseKey} {
		if !utf8.ValidString(s) {
			return nil, ErrInvalidUTF8
		}
	}
	if c.Title == "" && c.Body == "" && len(c.Data) == 0 && len(c.Attachments) == 0 {
		return nil, ErrEmptyMessage
	}
	if c.Sound != "" && !soundName.MatchString(c.Sound) {
		return nil, ErrSoundNotName
	}
	if c.ImageURL != "" && !isHTTPS(c.ImageURL) {
		return nil, ErrImageNotHTTPS
	}
	priority := strings.ToLower(c.AndroidPriority)
	switch priority {
	case "", "high", "normal":
	default:
		return nil, ErrBadPriority
	}
	if c.TTLSeconds < 0 || c.TTLSeconds > 2419200 {
		return nil, ErrTTLRange
	}

	data := make(map[string]string, len(c.Data)+1)
	for k, v := range c.Data {
		if reservedDataKey(k) {
			return nil, ErrDataKey
		}
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return nil, ErrInvalidUTF8
		}
		data[k] = v
	}
	if len(c.Attachments) > 0 {
		if _, taken := data["attachments"]; taken {
			return nil, ErrReservedData
		}
		for _, a := range c.Attachments {
			if !isHTTPS(a.URL) {
				return nil, ErrAttachmentURL
			}
		}
		raw, err := json.Marshal(c.Attachments)
		if err != nil {
			return nil, err
		}
		data["attachments"] = string(raw)
	}

	m := wireMessage{}
	if c.Title != "" || c.Body != "" || c.ImageURL != "" {
		m.Notification = &wireNotification{Title: c.Title, Body: c.Body, Image: c.ImageURL}
	}
	if len(data) > 0 {
		m.Data = data
	}

	android := &wireAndroid{CollapseKey: c.CollapseKey}
	if priority != "" {
		android.Priority = strings.ToUpper(priority)
	}
	if c.TTLSeconds > 0 {
		android.TTL = strconv.Itoa(c.TTLSeconds) + "s"
	}
	if c.Sound != "" || c.ChannelID != "" {
		android.Notification = &wireAndroidNotification{Sound: c.Sound, ChannelID: c.ChannelID}
	}
	if *android != (wireAndroid{}) {
		m.Android = android
	}

	apns := &wireAPNS{Headers: map[string]string{}}
	if c.CollapseKey != "" {
		apns.Headers["apns-collapse-id"] = c.CollapseKey
	}
	if priority == "normal" {
		apns.Headers["apns-priority"] = "5"
	}
	aps := wireAPS{Sound: c.Sound}
	if c.ImageURL != "" {
		// iOS shows the picture only through the app's Notification
		// Service Extension, which runs only for mutable content.
		aps.MutableContent = 1
		apns.FCMOptions = &wireImageOption{Image: c.ImageURL}
	}
	if aps != (wireAPS{}) {
		apns.Payload = &wireAPNSPayload{APS: aps}
	}
	if len(apns.Headers) == 0 {
		apns.Headers = nil
	}
	if apns.Headers != nil || apns.Payload != nil || apns.FCMOptions != nil {
		m.APNS = apns
	}

	web := &wireWebpush{}
	if c.TTLSeconds > 0 {
		web.Headers = map[string]string{"TTL": strconv.Itoa(c.TTLSeconds)}
	}
	if c.ImageURL != "" {
		web.Notification = &wireImageOption{Image: c.ImageURL}
	}
	if web.Headers != nil || web.Notification != nil {
		m.Webpush = web
	}

	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxMessageBytes {
		return nil, ErrTooLarge
	}
	return out, nil
}

func isHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Fits reports whether payload, addressed to target, is within FCM's limit.
// The target is counted because it is part of the message FCM measures.
func Fits(payload []byte, target string) bool {
	return len(payload)+len(target)+len(`"condition":"",`) <= MaxMessageBytes
}

// SortedKeys is a helper for deterministic hashing of a request.
func SortedKeys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}

// The fixed parts of a request body around a message.
var (
	prefixSend     = []byte(`{"validate_only":false,"message":{"`)
	prefixValidate = []byte(`{"validate_only":true,"message":{"`)
	targetOpen     = []byte(`":"`)
)

// Template is a message ready to be addressed: the request body split where
// the target goes.
type Template struct {
	field []byte
	// rest is the message object's fields after the target, ending with the
	// closing braces of the message and the request.
	rest []byte
	kind entities.TargetKind
}

// NewTemplate prepares payload, as Build returns it, for targets of kind.
func NewTemplate(kind entities.TargetKind, payload []byte) Template {
	inner := []byte{}
	if len(payload) > 2 {
		// payload is `{...}`: keep its fields, after a comma.
		inner = append(inner, ',')
		inner = append(inner, payload[1:len(payload)-1]...)
	}
	rest := make([]byte, 0, 1+len(inner)+2)
	rest = append(rest, '"')
	rest = append(rest, inner...)
	rest = append(rest, '}', '}')
	return Template{field: []byte(kind.FieldName()), rest: rest, kind: kind}
}

// Append writes the request body for one target to dst and returns it. It
// does not allocate when dst has room, which is what a pooled buffer gives it.
//
// A token is appended as it is, which is safe because ValidToken admits no
// character JSON would need escaped. A topic is the same. A condition is
// escaped.
func (t Template) Append(dst []byte, target string, validateOnly bool) []byte {
	if validateOnly {
		dst = append(dst, prefixValidate...)
	} else {
		dst = append(dst, prefixSend...)
	}
	dst = append(dst, t.field...)
	dst = append(dst, targetOpen...)
	if t.kind == entities.TargetCondition {
		dst = appendEscaped(dst, target)
	} else {
		dst = append(dst, target...)
	}
	return append(dst, t.rest...)
}

const hexDigits = "0123456789abcdef"

// appendEscaped writes s as the inside of a JSON string.
func appendEscaped(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			dst = append(dst, '\\', c)
		case c < 0x20:
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
		default:
			dst = append(dst, c)
		}
	}
	return dst
}
