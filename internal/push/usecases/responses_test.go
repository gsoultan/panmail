package usecases

import (
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/push/fcm/fcmtest"
	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
)

// FCM's answer is kept for each device, and nothing of the OAuth exchange
// before it. A device FCM was not asked about has none.
func TestFCMAnswersAreKept(t *testing.T) {
	h := newHarness(t)
	p := h.provider()
	h.fake.Respond = func(r fcmtest.Request) fcmtest.Reply {
		if r.Token() == tokB {
			return fcmtest.Error(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found.")
		}
		return fcmtest.Accepted()
	}
	r := h.send(p, "k1", tokA, tokB)
	h.worker.RunOnce(t.Context())
	rs := h.pushes.Responses(t.Context(), storetest.TenantA, r.Message.ID)
	for i, want := range []struct {
		status int32
		part   string
	}{{200, `"name"`}, {404, "UNREGISTERED"}} {
		got := responses.Of(rs, r.Deliveries[i].ID)
		if len(got) != 1 || got[0].Source != "FCM" || got[0].HttpStatus != want.status || !strings.Contains(got[0].Body, want.part) {
			t.Errorf("delivery %d: %v", i, got)
		}
	}
	again := h.send(p, "k2", tokB)
	h.worker.RunOnce(t.Context())
	if rs := h.pushes.Responses(t.Context(), storetest.TenantA, again.Message.ID); len(rs) != 0 {
		t.Errorf("a skipped device has %+v", rs)
	}
}
