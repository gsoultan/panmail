package postgres

import (
	"testing"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
	"github.com/gsoultan/panmail/internal/event/repositories/stores"
	"github.com/gsoultan/panmail/internal/storetest"
)

// The delivery list shows one row per recipient of a message: its latest
// state. A message to two people with two events each is two rows, each the
// newer of its pair.
func TestListLatestOnlyKeepsTheNewestEventPerRecipient(t *testing.T) {
	s, w := newStore(t)
	base := time.Now().UTC().Truncate(time.Second)

	at := func(name, recipient string, typ panmailv1.EmailEventType, offset time.Duration) *entities.EmailEvent {
		e := ev(name, recipient, typ, base.Add(offset))
		e.MessageID = storetest.ID("msg-shared")
		return e
	}
	writeEvents(t, s, w,
		at("a-sent", "a@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, -3*time.Second),
		at("a-delivered", "a@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED, -1*time.Second),
		at("b-sent", "b@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, -4*time.Second),
		at("b-bounced", "b@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_BOUNCED, -2*time.Second),
	)

	got, next, err := s.List(t.Context(), storetest.TenantA, stores.ListFilter{PageSize: 10, LatestOnly: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if next != "" {
		t.Errorf("next token %q on a single page", next)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows; want one per recipient (2)", len(got))
	}
	if got[0].ID != storetest.ID("a-delivered") || got[1].ID != storetest.ID("b-bounced") {
		t.Errorf("rows = %s, %s; want a-delivered then b-bounced", got[0].ID, got[1].ID)
	}
	if got[0].Type != panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED || got[0].Recipient != "a@example.com" {
		t.Errorf("first row read back as %v for %q", got[0].Type, got[0].Recipient)
	}

	// Paged one at a time, the same two rows come back in the same order.
	page1, token, err := s.List(t.Context(), storetest.TenantA, stores.ListFilter{PageSize: 1, LatestOnly: true})
	if err != nil || len(page1) != 1 || token == "" {
		t.Fatalf("first page: %v, %d rows, token %q", err, len(page1), token)
	}
	page2, _, err := s.List(t.Context(), storetest.TenantA, stores.ListFilter{PageSize: 1, LatestOnly: true, PageToken: token})
	if err != nil || len(page2) != 1 {
		t.Fatalf("second page: %v, %d rows", err, len(page2))
	}
	if page1[0].ID != storetest.ID("a-delivered") || page2[0].ID != storetest.ID("b-bounced") {
		t.Errorf("pages = %s, %s; want a-delivered then b-bounced", page1[0].ID, page2[0].ID)
	}

	// The filters apply before the ranking, on either path.
	for _, latest := range []bool{false, true} {
		got, _, err := s.List(t.Context(), storetest.TenantA, stores.ListFilter{
			PageSize: 10, LatestOnly: latest, Recipient: "B@EXAMPLE", MessageID: storetest.ID("msg-shared"),
		})
		if err != nil {
			t.Fatalf("filtered List (latest %v): %v", latest, err)
		}
		want := 2
		if latest {
			want = 1
		}
		if len(got) != want {
			t.Errorf("latest %v: a case-insensitive recipient match found %d rows; want %d", latest, len(got), want)
		}
		for _, e := range got {
			if e.Recipient != "b@example.com" {
				t.Errorf("latest %v: row for %q passed a filter on b@example", latest, e.Recipient)
			}
		}
	}
}

// A window is counted from the events rather than the lifetime counters, so
// it sees only what falls inside it.
func TestGetMetricsForAWindowCountsOnlyItsEvents(t *testing.T) {
	s, w := newStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	writeEvents(t, s, w,
		ev("old", "a@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, base.Add(-48*time.Hour)),
		ev("in-1", "a@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, base.Add(-time.Hour)),
		ev("in-2", "b@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_SENT, base.Add(-30*time.Minute)),
		ev("in-3", "b@example.com", panmailv1.EmailEventType_EMAIL_EVENT_TYPE_DELIVERED, base.Add(-20*time.Minute)),
	)

	got, err := s.GetMetrics(t.Context(), storetest.TenantA, base.Add(-24*time.Hour), base)
	if err != nil {
		t.Fatalf("GetMetrics: %v", err)
	}
	if got["SENT"] != 2 || got["DELIVERED"] != 1 || len(got) != 2 {
		t.Errorf("window counts = %v; want SENT 2 and DELIVERED 1", got)
	}

	lifetime, err := s.GetMetrics(t.Context(), storetest.TenantA, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("GetMetrics: %v", err)
	}
	if lifetime["SENT"] != 3 {
		t.Errorf("lifetime SENT = %d; want 3", lifetime["SENT"])
	}
}
