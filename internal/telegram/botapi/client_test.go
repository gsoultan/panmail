package botapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const token = "123456789:AAEexampleexampleexampleexample_abc"

func TestTokensAreValidated(t *testing.T) {
	if !ValidToken(token) || ValidToken("123:short") || ValidToken("abc:"+strings.Repeat("a", 35)) {
		t.Error("ValidToken is wrong")
	}
	if _, err := New(http.DefaultClient, "http://x", "nope"); err == nil {
		t.Error("New took a malformed token")
	}
}

func TestErrorsCarryTelegramsAnswerAndNeverTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`)
	}))
	defer srv.Close()
	c, err := New(srv.Client(), srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Send(context.Background(), Outgoing{ChatID: "1", Type: "text", Text: "hi"})
	var api *APIError
	if !errors.As(err, &api) || api.Code != 429 || api.RetryAfter != 7*time.Second {
		t.Fatalf("err = %#v", err)
	}

	dead, _ := New(http.DefaultClient, "http://127.0.0.1:1", token)
	_, err = dead.GetMe(context.Background())
	var te *TransportError
	if !errors.As(err, &te) || !te.Dial {
		t.Fatalf("a refused connection = %#v", err)
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "AAEexample") {
		t.Errorf("the token leaked: %v", err)
	}
}

func TestAFileGoesAsMultipart(t *testing.T) {
	var got struct {
		ct, chat, caption, markup string
		file                      []byte
		name                      string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendDocument") {
			http.NotFound(w, r)
			return
		}
		got.ct = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		got.chat, got.caption, got.markup = r.FormValue("chat_id"), r.FormValue("caption"), r.FormValue("reply_markup")
		f, fh, err := r.FormFile("document")
		if err == nil {
			got.file, _ = io.ReadAll(f)
			got.name = fh.Filename
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":5,"date":1,"chat":{"id":1,"type":"private"},"document":{"file_id":"F1"}}}`)
	}))
	defer srv.Close()
	c, _ := New(srv.Client(), srv.URL, token)
	m, err := c.Send(context.Background(), Outgoing{
		ChatID: "1", Type: "document", Text: "invoice", Upload: &Upload{Name: "in\"voice.pdf", Content: []byte("%PDF")},
		Buttons: [][]Button{{{Text: "Pay", URL: "https://pay.example"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := m.File(); !ok || f.FileID != "F1" {
		t.Errorf("file = %+v", f)
	}
	if !strings.HasPrefix(got.ct, "multipart/form-data") || got.chat != "1" || got.caption != "invoice" ||
		string(got.file) != "%PDF" || got.name != "invoice.pdf" || !strings.Contains(got.markup, "pay.example") {
		t.Errorf("request = %+v", got)
	}
}

func TestMessagesAreRead(t *testing.T) {
	m := &Message{Photo: []PhotoSize{{FileID: "small"}, {FileID: "big"}}, Caption: "look"}
	if f, _ := m.File(); m.Kind() != "photo" || f.FileID != "big" || m.Body() != "look" {
		t.Errorf("photo = %s %+v %q", m.Kind(), f, m.Body())
	}
	loc := &Message{Location: &Location{Latitude: -6.2, Longitude: 106.8}}
	if loc.Kind() != "location" || !strings.HasPrefix(loc.Body(), "-6.2") {
		t.Errorf("location = %s %q", loc.Kind(), loc.Body())
	}
	if (Chat{ID: -100, Title: "Group"}).Label() != "Group" || (Chat{FirstName: "Budi", LastName: "S"}).Label() != "Budi S" {
		t.Error("Label")
	}
}
