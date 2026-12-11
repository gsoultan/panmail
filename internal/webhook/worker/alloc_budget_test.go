package worker

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/pkg/allocbudget"
)

// The shape of a delivery event as the event pipeline hands it over.
type budgetPayload struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
	Recipient string `json:"recipient"`
	Type      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
}

// Every delivered recipient builds one envelope per event, and every attempt
// signs it. Budgets are the measured counts: an allocation added to either
// fails the test.
//
// The envelope was a map[string]any at 19; what is left is encoding/json's.
func TestBuildingAnEnvelopeStaysWithinItsAllocationBudget(t *testing.T) {
	const budget = 5
	payload := &budgetPayload{ID: "e1", MessageID: "m1", Recipient: "someone@example.com", Type: "delivered", Timestamp: 1767225600}
	now := time.Unix(1767225600, 0)
	allocbudget.Check(t, "building an envelope", budget, func() {
		_, _ = Envelope("tenant-1", panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED, payload, now)
	})
}

// Signing was 11. What is left is crypto/hmac's own state, kept on purpose: a
// hand-rolled HMAC to save seven small allocations per attempt is not a trade
// worth making in signing code.
func TestSigningStaysWithinItsAllocationBudget(t *testing.T) {
	const budget = 9
	body := []byte(`{"data":{"id":"e1"},"event":"x","tenant_id":"t","timestamp":1}`)
	allocbudget.Check(t, "signing", budget, func() {
		_ = sign("whsec_test_secret", 1767225600, body)
	})
}

// Subscribers verify and parse this body; its bytes are a contract. It was a
// map, which encoding/json writes with sorted keys, and it must stay exactly
// that.
func TestTheEnvelopeKeepsItsWireFormat(t *testing.T) {
	payload := &budgetPayload{ID: "e1", MessageID: "m1", Recipient: "someone@example.com", Type: "delivered", Timestamp: 1767225600}
	got, err := Envelope("tenant-1", panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED, payload, time.Unix(1767225600, 0))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(map[string]any{
		"event":     panmailv1.WebhookTriggerEvent_WEBHOOK_TRIGGER_EVENT_MAIL_DELIVERED.String(),
		"tenant_id": "tenant-1",
		"timestamp": int64(1767225600),
		"data":      payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("envelope changed on the wire:\n got %s\nwant %s", got, want)
	}
}

// The signature a receiver checks: HMAC-SHA256 over "<timestamp>.<body>".
func TestTheSignatureIsUnchanged(t *testing.T) {
	body := []byte(`{"a":1}`)
	mac := hmac.New(sha256.New, []byte("whsec_test_secret"))
	mac.Write([]byte("1767225600."))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if got := sign("whsec_test_secret", 1767225600, body); got != want {
		t.Fatalf("sign = %s, want %s", got, want)
	}
}
