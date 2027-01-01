package usecases

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	qontak "github.com/gsoultan/qontak-sdk"
	"github.com/gsoultan/qontak-sdk/qontaktest"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

func (e *env) setLog(id string, entries ...qontak.BroadcastLogEntry) {
	e.fake.Lock()
	defer e.fake.Unlock()
	e.fake.Logs[id] = entries
}

func (e *env) logReads(id string) int {
	n := 0
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/broadcasts/"+id+"/whatsapp/log") {
			n++
		}
	}
	return n
}

// A send whose webhook never comes gets its status, and WhatsApp's reason,
// from Qontak's broadcast log.
func TestStatusComesFromTheBroadcastLogWithoutAWebhook(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{
		ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001", "628110002"),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunOnce(ctx)
	get := func() map[string]*entities.Delivery {
		t.Helper()
		_, ds, err := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
		if err != nil || len(ds) != 2 {
			t.Fatalf("deliveries = %+v, %v", ds, err)
		}
		return map[string]*entities.Delivery{ds[0].ToNumber: ds[0], ds[1].ToNumber: ds[1]}
	}
	ds := get()
	failed, sent := ds["628110001"].BroadcastID, ds["628110002"].BroadcastID
	e.setLog(failed, qontak.BroadcastLogEntry{
		ContactPhoneNumber: "+628110001", Status: "failed", WhatsAppMessageID: "wamid.1", WhatsAppErrorMessage: "(#132001) Template name does not exist in the translation",
	})
	e.setLog(sent, qontak.BroadcastLogEntry{ContactPhoneNumber: "628110002", Status: "sent", WhatsAppMessageID: "n/a", WhatsAppErrorMessage: "n/a"})

	if n := e.worker.CheckStatuses(ctx); n != 0 || e.logReads(failed) != 0 {
		t.Fatalf("checked before the webhook had its chance: %d changed", n)
	}
	e.clock.add(2 * time.Minute)
	if n := e.worker.CheckStatuses(ctx); n != 2 {
		t.Fatalf("changed = %d, want 2", n)
	}
	ds = get()
	if d := ds["628110001"]; d.Status != entities.StatusFailed || !strings.HasPrefix(d.ErrorText, "Template not found") || !strings.Contains(d.ErrorText, "132001") || d.WaMessageID != "wamid.1" {
		t.Errorf("failed delivery = %+v", d)
	}
	if d := ds["628110002"]; d.Status != entities.StatusSent || d.ErrorText != "" || d.WaMessageID != "" {
		t.Errorf("sent delivery = %+v", d)
	}
	if got := e.notes.of(panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_WHATSAPP_STATUS); len(got) != 2 {
		t.Errorf("status events = %+v", got)
	}

	// The failure is final; the sent one is followed until delivered.
	e.setLog(sent, qontak.BroadcastLogEntry{ContactPhoneNumber: "628110002", Status: "delivered"})
	e.clock.add(5 * time.Minute)
	if n := e.worker.CheckStatuses(ctx); n != 1 || get()["628110002"].Status != entities.StatusDelivered {
		t.Errorf("changed = %d, delivery = %+v", n, get()["628110002"])
	}
	if n := e.logReads(failed); n != 1 {
		t.Errorf("a failed send's log was read %d times", n)
	}
}

// A provider saved with no number, as Cloud API ones were, gets it when it
// is verified, and keeps its secret.
func TestVerifyFillsInACloudNumber(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	setCloud := func(phone string) {
		e.fake.Lock()
		defer e.fake.Unlock()
		in := &e.fake.Integrations[0]
		in.TargetChannel, in.Settings.ServerWaID, in.Settings.PhoneNumber = qontak.ChannelWhatsAppCloud, "", phone
	}
	setCloud("")
	p := e.provider()
	if p.PhoneNumber != "" {
		t.Fatalf("number = %q", p.PhoneNumber)
	}
	setCloud("+62 851-0000-0000")
	for range 2 {
		if r, err := e.providers.Verify(ctx, storetest.TenantA, p.ID); err != nil || !r.OK || r.Provider.PhoneNumber != "6285100000000" {
			t.Fatalf("Verify = %+v, %v", r, err)
		}
	}
	if got, err := e.repo.GetProvider(ctx, storetest.TenantA, p.ID, false); err != nil || got.PhoneNumber != "6285100000000" || !got.Cloud {
		t.Errorf("provider = %+v, %v", got, err)
	}
}

// A send Qontak says nothing of is asked about less and less, then left.
func TestStatusChecksBackOffAndStop(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.provider()
	res, err := e.sends.Send(ctx, storetest.TenantA, SendInput{ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients("628110001")})
	if err != nil {
		t.Fatal(err)
	}
	e.worker.RunOnce(ctx)
	_, ds, _ := e.sends.Get(ctx, storetest.TenantA, res.Message.ID)
	id := ds[0].BroadcastID
	for range 24 * 60 {
		e.clock.add(time.Minute)
		e.worker.CheckStatuses(ctx)
	}
	n := e.logReads(id)
	if n < 10 || n > 70 {
		t.Errorf("a day of silence cost %d log reads", n)
	}
	e.clock.add(statusCheckWindow)
	e.worker.CheckStatuses(ctx)
	if got := e.logReads(id); got != n || len(e.worker.checks.next) != 0 {
		t.Errorf("still checked after the window: %d reads, %d remembered", got-n, len(e.worker.checks.next))
	}
}
