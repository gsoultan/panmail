package usecases

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gsoultan/panmail/internal/telegram/entities"
)

const testToken = "123456789:AAEexampleexampleexampleexample_abc"

// apiCall is one call the fake Bot API took.
type apiCall struct {
	method string
	fields map[string]any
	// upload is a multipart file's bytes; nil for a JSON call.
	upload   []byte
	fileName string
}

type apiReply struct {
	status int
	body   string
}

// fakeAPI is a Bot API: it checks the token, records calls, and answers
// each method with a queued reply or a plausible default.
type fakeAPI struct {
	srv *httptest.Server

	mu      sync.Mutex
	calls   []apiCall
	queued  map[string][]apiReply
	nextID  int64
	nextFID int
	webhook string
	files   map[string][]byte
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{queued: map[string][]apiReply{}, nextID: 100, files: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// queue makes the next call of method answer with status and body.
func (f *fakeAPI) queue(method string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued[method] = append(f.queued[method], apiReply{status, body})
}

func (f *fakeAPI) fail(method string, code int, description string, params string) {
	body := fmt.Sprintf(`{"ok":false,"error_code":%d,"description":%q`, code, description)
	if params != "" {
		body += `,"parameters":` + params
	}
	f.queue(method, code, body+"}")
}

func (f *fakeAPI) of(method string) []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []apiCall
	for _, c := range f.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+testToken+"/"); ok {
		f.mu.Lock()
		b, found := f.files[rest]
		f.mu.Unlock()
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(b)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	tok, method, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 {
		http.NotFound(w, r)
		return
	}
	if tok != testToken {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
		return
	}
	c := apiCall{method: method, fields: map[string]any{}}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for k, v := range r.MultipartForm.Value {
			var x any
			if json.Unmarshal([]byte(v[0]), &x) == nil && !strings.HasPrefix(v[0], "-") && k != "chat_id" {
				c.fields[k] = x
			} else {
				c.fields[k] = v[0]
			}
		}
		for _, fhs := range r.MultipartForm.File {
			fh := fhs[0]
			file, _ := fh.Open()
			c.upload, _ = io.ReadAll(file)
			c.fileName = fh.Filename
			file.Close()
		}
	} else {
		_ = json.NewDecoder(r.Body).Decode(&c.fields)
	}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	var reply *apiReply
	if q := f.queued[method]; len(q) > 0 {
		reply, f.queued[method] = &q[0], q[1:]
	}
	f.mu.Unlock()
	if reply != nil {
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
		return
	}
	result, err := f.answer(c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func (f *fakeAPI) answer(c apiCall) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch c.method {
	case "getMe":
		return map[string]any{"id": 123456789, "is_bot": true, "first_name": "Acme", "username": "acme_bot", "can_join_groups": true}, nil
	case "setWebhook":
		f.webhook, _ = c.fields["url"].(string)
		return true, nil
	case "deleteWebhook":
		f.webhook = ""
		return true, nil
	case "getWebhookInfo":
		return map[string]any{"url": f.webhook, "pending_update_count": 0}, nil
	case "getFile":
		return map[string]any{"file_id": c.fields["file_id"], "file_path": "documents/file_1.pdf", "file_size": 5}, nil
	}
	if !strings.HasPrefix(c.method, "send") {
		return nil, fmt.Errorf("unexpected method %s", c.method)
	}
	f.nextID++
	chatID := fmt.Sprint(c.fields["chat_id"])
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		id = -100777 // a channel named by its @username
	}
	chatType := "private"
	if id < 0 {
		chatType = "channel"
	}
	msg := map[string]any{
		"message_id": f.nextID, "date": 1765000000,
		"chat": map[string]any{"id": id, "type": chatType, "first_name": "Budi", "username": "budi"},
	}
	if c.method != "sendMessage" {
		fid := ""
		if s, ok := c.fields[strings.TrimPrefix(strings.ToLower(c.method), "send")].(string); ok && c.upload == nil {
			fid = s
		} else {
			f.nextFID++
			fid = fmt.Sprintf("FILE%d", f.nextFID)
		}
		switch c.method {
		case "sendPhoto":
			msg["photo"] = []map[string]any{{"file_id": fid, "width": 90, "height": 90}}
		default:
			msg["document"] = map[string]any{"file_id": fid, "file_name": c.fileName, "mime_type": "application/pdf", "file_size": len(c.upload)}
		}
	}
	return msg, nil
}

// RunOnceSerial is RunOnce with the sends taken one at a time, in the
// order they were queued, for tests whose replies are queued in that order.
func (w *Worker) RunOnceSerial(ctx context.Context) int {
	ds, err := w.repo.ClaimDue(ctx, w.now(), claimLease, batchSize)
	if err != nil {
		panic(err)
	}
	slices.SortFunc(ds, func(a, b *entities.Delivery) int { return strings.Compare(a.ChatID, b.ChatID) })
	for _, d := range ds {
		m, _ := w.repo.GetMessage(ctx, d.TenantID, d.MessageID)
		b, _ := w.bot(ctx, d.BotID)
		w.deliver(ctx, d, m, b)
	}
	return len(ds)
}
