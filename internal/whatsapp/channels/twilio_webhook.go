package channels

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// VerifyTwilio checks X-Twilio-Signature: the base64 HMAC-SHA1, under the
// auth token, of the full URL Twilio called followed by each POST parameter's
// name and value, sorted by name.
func VerifyTwilio(authToken, fullURL string, form url.Values, signature string) bool {
	if authToken == "" || signature == "" {
		return false
	}
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return false
	}
	var b strings.Builder
	b.WriteString(fullURL)
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		for _, v := range form[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	return hmac.Equal(got, mac.Sum(nil))
}

// twilioStatus maps Twilio's message statuses onto Panmail's.
func twilioStatus(s string) string {
	switch s {
	case "queued", "accepted", "sending", "scheduled":
		return "pending"
	case "sent", "delivered", "read":
		return s
	case "failed", "undelivered", "canceled":
		return "failed"
	}
	return ""
}

// formJSON is a form as a JSON object, its fields sorted by name.
func formJSON(form url.Values) string {
	flat := make(map[string]string, len(form))
	for k := range form {
		flat[k] = form.Get(k)
	}
	b, err := json.Marshal(flat)
	if err != nil {
		return ""
	}
	return string(b)
}

func twilioMediaType(ct string) string {
	switch {
	case strings.HasPrefix(ct, "image/"):
		return TypeImage
	case strings.HasPrefix(ct, "video/"):
		return TypeVideo
	case strings.HasPrefix(ct, "audio/"):
		return TypeAudio
	}
	return TypeDocument
}

// ParseTwilio reads a webhook call from Twilio: a customer's message, or a
// status callback for a message Panmail sent. now stamps a message, since
// Twilio's webhooks carry no time.
func ParseTwilio(form url.Values, now time.Time) Inbound {
	var in Inbound
	sid := form.Get("MessageSid")
	if sid == "" {
		return in
	}
	if st := form.Get("MessageStatus"); st != "" && st != "received" {
		su := StatusUpdate{
			SenderID: digits(strings.TrimPrefix(form.Get("From"), "whatsapp:")), ID: sid,
			Recipient: digits(strings.TrimPrefix(form.Get("To"), "whatsapp:")), Status: twilioStatus(st), Raw: formJSON(form),
		}
		if code := form.Get("ErrorCode"); code != "" && code != "0" {
			su.Status = "failed"
			n, _ := strconv.Atoi(code)
			su.Error = FailureReason(n, form.Get("ErrorMessage"))
			if n == 0 {
				su.Error = strings.TrimSpace(form.Get("ErrorMessage") + " (Twilio error " + code + ")")
			}
		}
		if su.Status != "" {
			in.Statuses = append(in.Statuses, su)
		}
		return in
	}
	from := form.Get("From")
	if !strings.HasPrefix(from, "whatsapp:") {
		return in
	}
	im := InMessage{
		SenderID: digits(strings.TrimPrefix(form.Get("To"), "whatsapp:")), ID: sid,
		From: digits(strings.TrimPrefix(from, "whatsapp:")), Name: form.Get("ProfileName"),
		Type: TypeText, Text: form.Get("Body"), At: now.UTC(),
	}
	if wa := digits(form.Get("WaId")); wa != "" {
		im.From = wa
	}
	if form.Get("NumMedia") != "" && form.Get("NumMedia") != "0" {
		im.Type = twilioMediaType(form.Get("MediaContentType0"))
		im.MediaURL = form.Get("MediaUrl0")
	}
	in.Messages = append(in.Messages, im)
	return in
}
