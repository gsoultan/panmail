package channels

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// VerifyMeta checks X-Hub-Signature-256: "sha256=" and the hex HMAC-SHA256
// of the raw body under the app secret.
func VerifyMeta(appSecret, signature string, body []byte) bool {
	if appSecret == "" {
		return false
	}
	hexSig, ok := strings.CutPrefix(strings.TrimSpace(signature), "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

type metaEnvelope struct {
	Object string `json:"object"`
	Entry  []struct {
		ID      string `json:"id"`
		Changes []struct {
			Field string          `json:"field"`
			Value json.RawMessage `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

type metaMessagesValue struct {
	Metadata struct {
		PhoneNumberID string `json:"phone_number_id"`
	} `json:"metadata"`
	Contacts []struct {
		WaID    string `json:"wa_id"`
		Profile struct {
			Name string `json:"name"`
		} `json:"profile"`
	} `json:"contacts"`
	Messages []struct {
		From      string `json:"from"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Text      *struct {
			Body string `json:"body"`
		} `json:"text"`
		Image    *metaInMedia `json:"image"`
		Document *metaInMedia `json:"document"`
		Audio    *metaInMedia `json:"audio"`
		Video    *metaInMedia `json:"video"`
		Sticker  *metaInMedia `json:"sticker"`
		Button   *struct {
			Text string `json:"text"`
		} `json:"button"`
		Interactive *struct {
			ButtonReply *struct {
				Title string `json:"title"`
			} `json:"button_reply"`
			ListReply *struct {
				Title string `json:"title"`
			} `json:"list_reply"`
		} `json:"interactive"`
	} `json:"messages"`
	Statuses []json.RawMessage `json:"statuses"`
}

// metaStatus is one of the statuses, read apart so that its own JSON is kept.
type metaStatus struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	RecipientID string `json:"recipient_id"`
	Errors      []struct {
		Code    int    `json:"code"`
		Title   string `json:"title"`
		Message string `json:"message"`
		Details *struct {
			Details string `json:"details"`
		} `json:"error_data"`
	} `json:"errors"`
}

// metaInMedia is a media message as Meta reports it: an id to fetch with
// the access token, never a public link, and the caption.
type metaInMedia struct {
	ID       string `json:"id"`
	Caption  string `json:"caption"`
	Filename string `json:"filename"`
}

type metaTemplateValue struct {
	Event                   string          `json:"event"`
	MessageTemplateID       json.RawMessage `json:"message_template_id"`
	MessageTemplateName     string          `json:"message_template_name"`
	MessageTemplateLanguage string          `json:"message_template_language"`
	Reason                  string          `json:"reason"`
}

// ParseMeta reads a webhook call from Meta. Fields Panmail has no use for
// are skipped, never an error.
func ParseMeta(body []byte) (Inbound, error) {
	var env metaEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Inbound{}, fmt.Errorf("meta webhook: %w", err)
	}
	var in Inbound
	if env.Object != "whatsapp_business_account" {
		return in, nil
	}
	for _, e := range env.Entry {
		for _, c := range e.Changes {
			switch c.Field {
			case "messages":
				var v metaMessagesValue
				if json.Unmarshal(c.Value, &v) == nil {
					metaMessages(&in, v)
				}
			case "message_template_status_update":
				var v metaTemplateValue
				if json.Unmarshal(c.Value, &v) == nil {
					id := strings.Trim(string(v.MessageTemplateID), `"`)
					if id != "" && id != "null" {
						in.Templates = append(in.Templates, TemplateUpdate{
							ID: id, Name: v.MessageTemplateName, Language: v.MessageTemplateLanguage,
							Status: strings.ToUpper(v.Event), Reason: metaReason(v.Reason),
						})
					}
				}
			}
		}
	}
	return in, nil
}

func metaReason(r string) string {
	if strings.EqualFold(r, "NONE") {
		return ""
	}
	return r
}

func metaMessages(in *Inbound, v metaMessagesValue) {
	sender := v.Metadata.PhoneNumberID
	names := map[string]string{}
	for _, c := range v.Contacts {
		names[c.WaID] = c.Profile.Name
	}
	for _, m := range v.Messages {
		if m.ID == "" || m.From == "" {
			continue
		}
		im := InMessage{SenderID: sender, ID: m.ID, From: digits(m.From), Name: names[m.From], Type: m.Type}
		if s, err := strconv.ParseInt(m.Timestamp, 10, 64); err == nil && s > 0 {
			im.At = time.Unix(s, 0).UTC()
		}
		var media *metaInMedia
		switch m.Type {
		case "text":
			if m.Text != nil {
				im.Text = m.Text.Body
			}
		case "image":
			media = m.Image
		case "document":
			media = m.Document
		case "audio":
			media = m.Audio
		case "video":
			media = m.Video
		case "sticker":
			media, im.Type = m.Sticker, TypeImage
		case "button":
			im.Type = TypeText
			if m.Button != nil {
				im.Text = m.Button.Text
			}
		case "interactive":
			im.Type = TypeText
			if i := m.Interactive; i != nil {
				if i.ButtonReply != nil {
					im.Text = i.ButtonReply.Title
				} else if i.ListReply != nil {
					im.Text = i.ListReply.Title
				}
			}
		}
		if media != nil {
			// Meta gives a media id that only the access token can fetch,
			// never a link a browser can open: the caption stands in.
			im.Text = media.Caption
			if im.Text == "" {
				im.Text = media.Filename
			}
		}
		in.Messages = append(in.Messages, im)
	}
	for _, raw := range v.Statuses {
		var s metaStatus
		if json.Unmarshal(raw, &s) != nil || s.ID == "" {
			continue
		}
		su := StatusUpdate{SenderID: sender, ID: s.ID, Recipient: digits(s.RecipientID), Status: s.Status, Raw: string(raw)}
		if len(s.Errors) > 0 {
			e := s.Errors[0]
			msg := e.Message
			if e.Details != nil && e.Details.Details != "" {
				msg = e.Details.Details
			}
			if msg == "" {
				msg = e.Title
			}
			su.Error = FailureReason(e.Code, msg)
			su.Status = "failed"
		}
		in.Statuses = append(in.Statuses, su)
	}
}
