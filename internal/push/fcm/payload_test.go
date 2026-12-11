package fcm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/push/entities"
)

const token = "dA1b2C3d4E5:APA91bHun4MxP5egoKMwt2KZFBaFUH-1RYqx-xYqLhmoPxx-Bj0kKfa0wdH6wTRL1W0bT9pVz7LMm9ZBQ0zQ9w8xM1"

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b)
	}
	return m
}

func TestBuildPictureAndSound(t *testing.T) {
	p, err := Build(Content{
		Title: "Order shipped", Body: "Arrives Friday", ImageURL: "https://cdn.example.com/box.jpg",
		Sound: "chime.caf", ChannelID: "orders", Data: map[string]string{"order": "42"},
		Attachments:     []Attachment{{Name: "invoice.pdf", URL: "https://cdn.example.com/i.pdf", MimeType: "application/pdf"}},
		CollapseKey:     "order-42",
		TTLSeconds:      3600,
		AndroidPriority: "normal",
	})
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, p)
	n := m["notification"].(map[string]any)
	if n["image"] != "https://cdn.example.com/box.jpg" || n["title"] != "Order shipped" {
		t.Errorf("notification = %v", n)
	}
	android := m["android"].(map[string]any)
	if android["priority"] != "NORMAL" || android["ttl"] != "3600s" || android["collapse_key"] != "order-42" {
		t.Errorf("android = %v", android)
	}
	if an := android["notification"].(map[string]any); an["sound"] != "chime.caf" || an["channel_id"] != "orders" {
		t.Errorf("android notification = %v", an)
	}
	apns := m["apns"].(map[string]any)
	aps := apns["payload"].(map[string]any)["aps"].(map[string]any)
	if aps["sound"] != "chime.caf" || aps["mutable-content"] != float64(1) {
		t.Errorf("aps = %v", aps)
	}
	if h := apns["headers"].(map[string]any); h["apns-priority"] != "5" || h["apns-collapse-id"] != "order-42" {
		t.Errorf("apns headers = %v", h)
	}
	data := m["data"].(map[string]any)
	if data["order"] != "42" || !strings.Contains(data["attachments"].(string), "invoice.pdf") {
		t.Errorf("data = %v", data)
	}
}

func TestBuildRefuses(t *testing.T) {
	cases := []struct {
		c    Content
		want error
	}{
		{Content{}, ErrEmptyMessage},
		{Content{Title: "x", Sound: "https://evil/sound.mp3"}, ErrSoundNotName},
		{Content{Title: "x", Sound: "../a"}, ErrSoundNotName},
		{Content{Title: "x", ImageURL: "http://plain.example/a.png"}, ErrImageNotHTTPS},
		{Content{Title: "x", Attachments: []Attachment{{URL: "ftp://a"}}}, ErrAttachmentURL},
		{Content{Title: "x", Attachments: []Attachment{{URL: "https://a/b"}}, Data: map[string]string{"attachments": "x"}}, ErrReservedData},
		{Content{Title: "x", Data: map[string]string{"google.x": "1"}}, ErrDataKey},
		{Content{Title: "x", AndroidPriority: "urgent"}, ErrBadPriority},
		{Content{Title: "x", TTLSeconds: -1}, ErrTTLRange},
		{Content{Title: "\xff"}, ErrInvalidUTF8},
		{Content{Body: strings.Repeat("a", MaxMessageBytes)}, ErrTooLarge},
	}
	for _, c := range cases {
		if _, err := Build(c.c); !errors.Is(err, c.want) {
			t.Errorf("Build(%+v) = %v, want %v", c.c, err, c.want)
		}
	}
}

func TestValidateTarget(t *testing.T) {
	if err := ValidateTarget(entities.TargetToken, token); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", `tok"en`, "tok\\en", "tok en", strings.Repeat("a", 513)} {
		if ValidateTarget(entities.TargetToken, bad) == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
	if ValidateTarget(entities.TargetTopic, "/topics/news-1") != nil || ValidateTarget(entities.TargetTopic, "a b") == nil {
		t.Error("topic check wrong")
	}
	if ValidateTarget(entities.TargetCondition, "'a' in topics && 'b' in topics") != nil || ValidateTarget(entities.TargetCondition, "") == nil {
		t.Error("condition check wrong")
	}
}

func TestTemplateAppend(t *testing.T) {
	p, err := Build(Content{Title: "Hi", Data: map[string]string{"k": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind   entities.TargetKind
		target string
		field  string
	}{
		{entities.TargetToken, token, "token"},
		{entities.TargetTopic, "news", "topic"},
		{entities.TargetCondition, `'a' in topics && "q\" \\` + "\n", "condition"},
	} {
		tmpl := NewTemplate(c.kind, p)
		for _, validate := range []bool{false, true} {
			m := decode(t, tmpl.Append(nil, c.target, validate))
			if m["validate_only"] != validate {
				t.Errorf("validate_only = %v", m["validate_only"])
			}
			msg := m["message"].(map[string]any)
			if msg[c.field] != c.target {
				t.Errorf("%s = %q, want %q", c.field, msg[c.field], c.target)
			}
			if msg["notification"].(map[string]any)["title"] != "Hi" {
				t.Errorf("message lost its fields: %v", msg)
			}
		}
	}
	// A payload with no fields still makes a valid message.
	m := decode(t, NewTemplate(entities.TargetTopic, []byte(`{}`)).Append(nil, "t", false))
	if m["message"].(map[string]any)["topic"] != "t" {
		t.Errorf("empty payload: %v", m)
	}
}

func TestAppendDoesNotAllocate(t *testing.T) {
	p, err := Build(Content{Title: "Hi", Body: "There", Data: map[string]string{"k": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := NewTemplate(entities.TargetToken, p)
	n := testing.AllocsPerRun(500, func() {
		buf := GetBuffer()
		*buf = tmpl.Append(*buf, token, false)
		PutBuffer(buf)
	})
	if n != 0 {
		t.Errorf("Append allocates %v times", n)
	}
}

func BenchmarkAppend(b *testing.B) {
	p, _ := Build(Content{Title: "Hi", Body: "There"})
	tmpl := NewTemplate(entities.TargetToken, p)
	b.ReportAllocs()
	for b.Loop() {
		buf := GetBuffer()
		*buf = tmpl.Append(*buf, token, false)
		PutBuffer(buf)
	}
}

func FuzzAppendCondition(f *testing.F) {
	f.Add(`'a' in topics`)
	f.Add("\"\\\x00\x1f ")
	p, _ := Build(Content{Title: "x"})
	tmpl := NewTemplate(entities.TargetCondition, p)
	f.Fuzz(func(t *testing.T, cond string) {
		if ValidateTarget(entities.TargetCondition, cond) != nil {
			return
		}
		var m map[string]any
		if err := json.Unmarshal(tmpl.Append(nil, cond, false), &m); err != nil {
			t.Fatalf("condition %q makes invalid JSON: %v", cond, err)
		}
		if got := m["message"].(map[string]any)["condition"]; got != cond {
			t.Fatalf("condition %q came back as %q", cond, got)
		}
	})
}
