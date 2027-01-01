package responses

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/storetest"
)

var at = time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

func send(message, subject, body string) Response {
	return Response{
		TenantID: storetest.TenantA, MessageID: message, Subject: subject, Kind: KindSend, Channel: ChannelWhatsApp,
		Source: "Qontak", HTTPStatus: 201, Body: body, At: at,
	}
}

func TestCleanMasksCredentials(t *testing.T) {
	for in, want := range map[string]string{
		`{"z":1,"access_token":"abc","a":{"Client-Secret":"s","n":12345678901234567890}}`: `{"z":1,"access_token":"[hidden]","a":{"Client-Secret":"[hidden]","n":12345678901234567890}}`,
		`{"credentials":{"user":"u","keys":["k",null,""]},"ok":true}`:                     `{"credentials":{"user":"[hidden]","keys":["[hidden]",null,""]},"ok":true}`,
		`[{"html":"<b>&"}]`:                        `[{"html":"<b>&"}]`,
		`250 2.0.0 Ok: queued as 4XyZ`:             `250 2.0.0 Ok: queued as 4XyZ`,
		`{"api_key":"abc","error":"cut`:            `{"api_key":[hidden],"error":"cut`,
		`bad request: Authorization: Bearer abc.d`: `bad request: Authorization: [hidden]`,
		"a\x00b\xff":                               "ab\uFFFD",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	long := Clean(`{"a":"` + strings.Repeat("é", maxBody) + `"}`)
	if len(long) > maxBody || !strings.HasSuffix(long, cutNote) {
		t.Errorf("a long body is %d bytes", len(long))
	}
}

func TestExternalKey(t *testing.T) {
	for in, want := range map[string]string{
		"<20270101.1@mg.example.com>":                     "20270101.1@mg.example.com",
		"14c5d75ce93.dfd.64b469.filter0001.16648.5515E0B": "14c5d75ce93.dfd.64b469",
		"Xk2Sd-Q.recvd-5c93-0":                            "Xk2Sd-Q",
		"883953f4-6105-42a2-a16a-77a8eac79483":            "883953f4-6105-42a2-a16a-77a8eac79483",
	} {
		if got := ExternalKey(in); got != want {
			t.Errorf("ExternalKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// The driver reads the whole body it would have read, a body longer than the
// copy included, and a call nobody captures is left alone.
func TestCaptureClient(t *testing.T) {
	body := strings.Repeat("x", maxCapture+100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := CaptureClient(&http.Client{})
	var got Captured
	for _, ctx := range []context.Context{t.Context(), WithCapture(t.Context(), &got)} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		read, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(read) != body {
			t.Errorf("the driver read %d bytes, want %d", len(read), len(body))
		}
	}
	if got.Status != http.StatusTeapot || len(got.Body) != maxCapture {
		t.Errorf("captured %d, %d bytes", got.Status, len(got.Body))
	}
}

func TestStoreKeepsTheLastAnswerPerTenant(t *testing.T) {
	ctx := t.Context()
	s := NewStore(storetest.NewConnection(t))
	newer := send("m1", "d1", `{"n":2}`)
	other := send("m1", "d2", `{"n":3}`)
	result := send("m1", "d1", `{"n":4}`)
	result.Kind, result.Via = KindDelivery, "webhook"
	if err := s.Save(ctx, []Response{send("m1", "d1", `{"n":1}`), newer, other, result}); err != nil {
		t.Fatal(err)
	}
	rs, err := s.List(ctx, storetest.TenantA, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 3 || len(Of(rs, "d2")) != 1 || len(Of(rs, "")) != 0 {
		t.Fatalf("responses = %+v", rs)
	}
	got := Of(rs, "d1")
	if len(got) != 2 || got[0].Body != newer.Body || got[0].HttpStatus != 201 || got[1].Body != result.Body || got[1].Via != "webhook" {
		t.Errorf("responses of d1 = %v", got)
	}
	if rs, err := s.List(ctx, storetest.TenantB, "m1"); err != nil || len(rs) != 0 {
		t.Errorf("another tenant sees %+v, %v", rs, err)
	}
}

// A mail service's webhook knows only its own id for the message; it lands on
// the send that id was given to, and either id finds both answers.
func TestStoreFilesADeliveryResultUnderItsSend(t *testing.T) {
	ctx := t.Context()
	rec := NewRecorder(NewStore(storetest.NewConnection(t)))
	mail := send("panmail-1", "to@example.com", "")
	mail.Channel, mail.Source, mail.ExternalID = ChannelEmail, "SendGrid", "abc"
	rec.Save(ctx, mail)
	hook := Response{
		TenantID: storetest.TenantA, Subject: "TO@example.com", Kind: KindDelivery, Channel: ChannelEmail,
		Source: "SendGrid", Via: "webhook", ExternalID: "abc.recvd-1-0", Body: `{"event":"delivered"}`, At: at,
	}
	rec.Save(ctx, hook)
	hook.ExternalID = "stranger.recvd-1-0"
	rec.Save(ctx, hook)

	for id, want := range map[string]int{"panmail-1": 2, "abc.recvd-1-0": 2, "stranger.recvd-1-0": 1, "none": 0} {
		rs, err := rec.store.List(ctx, storetest.TenantA, id)
		if err != nil || len(rs) != want {
			t.Errorf("List(%q) = %+v, %v; want %d", id, rs, err, want)
		}
	}
	rs, _ := rec.store.List(ctx, storetest.TenantA, "panmail-1")
	if n := len(Of(rs, "to@example.com")); n != 2 {
		t.Errorf("the send's recipient has %d responses, want 2: %+v", n, rs)
	}
}

func TestPrunerKeepsOtherChannels(t *testing.T) {
	ctx := t.Context()
	s := NewStore(storetest.NewConnection(t))
	mail := send("mail", "a", "{}")
	mail.Channel = ChannelEmail
	if err := s.Save(ctx, []Response{mail, send("wa", "b", "{}")}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Pruner(ChannelEmail).PruneBefore(ctx, at); err != nil || n != 0 {
		t.Errorf("pruned %d at the cutoff, %v", n, err)
	}
	if n, err := s.Pruner(ChannelEmail, ChannelPush).PruneBefore(ctx, at.Add(time.Second)); err != nil || n != 1 {
		t.Errorf("pruned %d, %v; want 1", n, err)
	}
	if rs, _ := s.List(ctx, storetest.TenantA, "wa"); len(rs) != 1 {
		t.Error("the WhatsApp response went with the email's")
	}
}

// One response that cannot be written does not cost the rest of its batch,
// and what is queued when the gateway stops is still written.
func TestRecorderWritesItsQueueAtShutdown(t *testing.T) {
	s := NewStore(storetest.NewConnection(t))
	rec := NewRecorder(s)
	ctx, cancel := context.WithCancel(t.Context())
	rec.running.Store(true)
	bad := send("m2", "x", `{"a":1}`)
	bad.TenantID = "33333333-3333-3333-3333-333333333333" // no such tenant
	rec.Save(ctx, bad)
	rec.Save(ctx, send("m1", "x", `{"token":"abc"}`))
	rec.Save(ctx, send("m3", "x", "")) // a status alone is an answer
	empty := send("m4", "x", "")
	empty.HTTPStatus = 0
	rec.Save(ctx, empty)
	cancel()
	rec.Start(ctx)
	rec.Save(ctx, send("m5", "x", "{}")) // after the stop, written at once
	for id, want := range map[string]int{"m1": 1, "m3": 1, "m4": 0, "m5": 1} {
		if rs, err := s.List(t.Context(), storetest.TenantA, id); err != nil || len(rs) != want {
			t.Errorf("%s: %d responses, %v; want %d", id, len(rs), err, want)
		}
	}
	rs, _ := s.List(t.Context(), storetest.TenantA, "m1")
	if len(rs) == 1 && rs[0].Body != `{"token":"[hidden]"}` {
		t.Errorf("stored %s", rs[0].Body)
	}
	var none *Recorder
	none.Save(t.Context(), send("m6", "x", "{}"))
}
