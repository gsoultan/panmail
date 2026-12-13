package channels

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	qontak "github.com/gsoultan/qontak-sdk"
)

// Qontak is a Mekari account, through the qontak-sdk client. Every Qontak
// call Panmail makes goes through that package; this adapts it to Driver and
// hands the client itself to what only Qontak does (broadcasts, webhook
// registration, room read marks).
type Qontak struct {
	C *qontak.Client
}

// NewQontak wraps a client.
func NewQontak(c *qontak.Client) *Qontak { return &Qontak{C: c} }

// QontakNumber reads what Qontak says of a channel integration.
func QontakNumber(in qontak.Integration) Number {
	return Number{
		SenderID: in.ID, PhoneNumber: digits(in.Settings.ServerWaID),
		AccountName: in.Settings.AccountName, Cloud: in.Cloud(),
	}
}

func (q *Qontak) Numbers(ctx context.Context) ([]Number, error) {
	list, err := q.C.ListWhatsAppIntegrations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Number, len(list))
	for i, in := range list {
		out[i] = QontakNumber(in)
	}
	return out, nil
}

func (q *Qontak) LookUp(ctx context.Context, senderID string) (Number, error) {
	in, err := q.C.GetIntegration(ctx, senderID)
	if err != nil {
		return Number{}, err
	}
	if !in.IsWhatsApp() {
		return Number{}, refuse("channel integration %s is %q, not a WhatsApp number", in.ID, in.TargetChannel)
	}
	return QontakNumber(in), nil
}

// QontakHeader converts a header to Qontak's shape.
func QontakHeader(h *Header) *qontak.HeaderParams {
	if h == nil {
		return nil
	}
	out := &qontak.HeaderParams{Format: h.Format, Params: make([]qontak.KeyValue, len(h.Params))}
	for i, p := range h.Params {
		out.Params[i] = qontak.KeyValue{Key: p.Key, Value: p.Value}
	}
	return out
}

// QontakButtons converts buttons to Qontak's shape.
func QontakButtons(bs []Button) []qontak.ButtonParam {
	if bs == nil {
		return nil
	}
	out := make([]qontak.ButtonParam, len(bs))
	for i, b := range bs {
		out[i] = qontak.ButtonParam{Index: b.Index, Type: b.Type, Value: b.Value}
	}
	return out
}

func (q *Qontak) SendTemplate(ctx context.Context, senderID string, s TemplateSend) (Sent, error) {
	body := make([]qontak.BodyParam, len(s.Values))
	for i, v := range s.Values {
		k := strconv.Itoa(i + 1)
		// On a direct send the text goes in value_text.
		body[i] = qontak.BodyParam{Key: k, Value: "var_" + k, ValueText: v}
	}
	b, err := q.C.SendDirect(ctx, qontak.DirectBroadcast{
		ToName: cmp.Or(s.ToName, s.ToNumber), ToNumber: s.ToNumber,
		MessageTemplateID: s.TemplateID, ChannelIntegrationID: senderID,
		Language:   qontak.Language{Code: s.Language},
		Parameters: qontak.Parameters{Header: QontakHeader(s.Header), Body: body, Buttons: QontakButtons(s.Buttons)},
	})
	if err != nil {
		return Sent{}, err
	}
	return Sent{ID: b.ID}, nil
}

func (q *Qontak) Reply(ctx context.Context, _ string, r Reply) (Sent, error) {
	m, err := q.C.SendSessionMessage(ctx, qontak.SessionMessage{
		RoomID: r.RoomID, Cloud: r.Cloud, As: qontak.AsAgent,
		Type: r.Type, Text: r.Text, FileURL: r.MediaURL, LocalID: r.LocalID,
	})
	if err != nil {
		return Sent{}, err
	}
	return Sent{ID: m.ID, URL: m.URL}, nil
}

// QontakTemplate reads a Qontak template.
func QontakTemplate(t qontak.Template) Template {
	out := Template{
		ID: t.ID, Name: t.Name, Language: t.Language, Category: t.Category,
		Status: strings.ToUpper(t.Status), Body: t.Body, Variables: len(qontak.Placeholders(t.Body)),
		Header: rawJSON(t.Header), Buttons: rawJSON(t.Buttons),
	}
	if t.Footer != nil {
		out.Footer = *t.Footer
	}
	return out
}

// HostMedia uploads a file through Qontak's file uploader.
func (q *Qontak) HostMedia(ctx context.Context, fileName string, r io.Reader) (string, error) {
	f, err := q.C.UploadFile(ctx, fileName, r)
	if err != nil {
		return "", err
	}
	if f.URL == "" {
		return "", errors.New("qontak: the file uploader answered without a URL")
	}
	return f.URL, nil
}

func (q *Qontak) Templates(ctx context.Context) ([]Template, error) {
	list, err := q.C.AllWhatsAppTemplates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Template, 0, len(list))
	for _, t := range list {
		if t.ID != "" {
			out = append(out, QontakTemplate(t))
		}
	}
	return out, nil
}

func (q *Qontak) CreateTemplate(ctx context.Context, n NewTemplate) error {
	body := qontak.TemplateComponent{Type: "BODY", Text: n.Body}
	if len(n.BodyExamples) > 0 {
		body.Example = &qontak.TemplateExample{BodyText: [][]string{n.BodyExamples}}
	}
	comps := []qontak.TemplateComponent{}
	if n.HeaderText != "" {
		comps = append(comps, qontak.TemplateComponent{Type: "HEADER", Format: "TEXT", Text: n.HeaderText})
	}
	comps = append(comps, body)
	if n.Footer != "" {
		comps = append(comps, qontak.TemplateComponent{Type: "FOOTER", Text: n.Footer})
	}
	_, err := q.C.CreateWhatsAppTemplate(ctx, qontak.CreateTemplateRequest{
		Name: n.Name, Category: n.Category, HSM: true,
		Attributes: []qontak.TemplateTranslation{{Language: n.Language, Components: comps}},
	})
	return err
}

// rawJSON keeps a JSON value as text, dropping null.
func rawJSON(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	return s
}

// digits keeps the digits of a phone number.
func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Placeholders counts a body's {{n}} places, the way all three APIs write
// them.
func Placeholders(body string) int { return len(qontak.Placeholders(body)) }
