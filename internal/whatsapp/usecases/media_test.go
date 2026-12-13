package usecases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/qontaktest"
)

var invoicePDF = []byte("%PDF-1.4\n% an invoice\n")

// fileServer serves invoicePDF at /files/invoice.pdf, as a customer's own
// storage would.
func fileServer(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files/invoice.pdf" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(invoicePDF)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestSendWithAnAttachmentHostsItOnQontak(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	files := fileServer(t)
	in := SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, IdempotencyKey: "invoice-1",
		Recipients: recipients("628110001"), HeaderFormat: "DOCUMENT",
		HeaderParams: []channels.KeyValue{{Key: "url", Value: files.URL + "/files/invoice.pdf"}, {Key: "filename", Value: "INV-1.pdf"}},
	}
	res, err := e.sends.Send(ctx, storetest.TenantA, in)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	uploads := e.fake.RequestsTo("POST /file_uploader")
	if len(uploads) != 1 || !bytes.Equal(uploads[0].Files["file"], invoicePDF) {
		t.Fatalf("uploads = %+v", uploads)
	}
	if n := e.worker.RunOnce(ctx); n != 1 {
		t.Fatalf("RunOnce claimed %d", n)
	}
	reqs := e.fake.RequestsTo("POST /broadcasts/whatsapp/direct")
	if len(reqs) != 1 {
		t.Fatalf("%d direct sends", len(reqs))
	}
	var body qontak.DirectBroadcast
	_ = json.Unmarshal(reqs[0].JSON, &body)
	h := body.Parameters.Header
	if h == nil || h.Format != "DOCUMENT" || len(h.Params) != 2 ||
		!strings.HasPrefix(h.Params[0].Value, e.fake.URL+"/cdn/") || h.Params[1].Value != "INV-1.pdf" {
		t.Fatalf("header = %s", reqs[0].JSON)
	}
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	if len(ds) != 1 || ds[0].Outcome != entities.OutcomeAccepted {
		t.Errorf("deliveries = %+v", ds)
	}

	// A repeat is the first send, not a second upload.
	again, err := e.sends.Send(ctx, storetest.TenantA, in)
	if err != nil || !again.Duplicate {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	if n := len(e.fake.RequestsTo("POST /file_uploader")); n != 1 {
		t.Errorf("%d uploads after a repeat", n)
	}
}

func TestSendRefusesAnAttachmentItCannotFetch(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	files := fileServer(t)
	_, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001"),
		HeaderFormat: "IMAGE", HeaderParams: []channels.KeyValue{{Key: "url", Value: files.URL + "/files/missing.png"}},
	})
	var inv *InvalidError
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.fake.RequestsTo("POST /broadcasts/whatsapp/direct")) + len(e.fake.RequestsTo("POST /file_uploader")); n != 0 {
		t.Errorf("%d calls to Qontak", n)
	}
}

func TestUploadMedia(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	url, err := e.providers.UploadMedia(ctx, storetest.TenantA, p.ID, "invoice.pdf", invoicePDF)
	if err != nil || !strings.HasPrefix(url, e.fake.URL+"/cdn/") {
		t.Fatalf("UploadMedia = %q, %v", url, err)
	}
	for _, bad := range []struct{ name, file string }{{"", "x"}, {"a/b.pdf", "x"}, {"ok.pdf", ""}} {
		if _, err := e.providers.UploadMedia(ctx, storetest.TenantA, p.ID, bad.name, []byte(bad.file)); err == nil {
			t.Errorf("UploadMedia(%q, %q) was taken", bad.name, bad.file)
		}
	}
}

type stubHost struct {
	channels.Driver
	got []byte
}

func (s *stubHost) HostMedia(_ context.Context, _ string, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	s.got = b
	return "https://cdn.example/x", err
}

func TestRehostRefusesAPrivateAddress(t *testing.T) {
	g := NewGateway()
	for _, link := range []string{"https://127.0.0.1:1/x.pdf", "https://[::1]:1/x.pdf", "http://example.com/x.pdf"} {
		_, err := g.rehost(context.Background(), entities.KindQontak, &stubHost{}, link, "")
		var inv *InvalidError
		if !errors.As(err, &inv) {
			t.Errorf("rehost(%s) = %v", link, err)
		}
	}
}

func TestRehostLeavesALinkForAProviderThatFetches(t *testing.T) {
	g := NewGateway()
	var d channels.Driver // Meta and Twilio are not MediaHosts
	got, err := g.rehost(context.Background(), entities.KindMeta, d, "https://files.example/x.pdf", "")
	if err != nil || got != "https://files.example/x.pdf" {
		t.Errorf("rehost = %q, %v", got, err)
	}
}

func TestCappedRefusesALargerFile(t *testing.T) {
	_, err := io.ReadAll(&capped{r: strings.NewReader("abcdef"), n: 3})
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Errorf("err = %v", err)
	}
	b, err := io.ReadAll(&capped{r: strings.NewReader("abc"), n: 3})
	if err != nil || string(b) != "abc" {
		t.Errorf("exact = %q, %v", b, err)
	}
}
