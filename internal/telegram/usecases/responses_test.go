package usecases

import (
	"strings"
	"testing"

	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/storetest"
)

// Telegram's answer is kept for a sent and a refused message alike, and the
// bot's token, which is in the URL called, is nowhere in it.
func TestTelegramAnswersAreKept(t *testing.T) {
	e := newEnv(t)
	b := e.bot()
	check := func(status int32, part string) {
		t.Helper()
		res := e.send(SendInput{BotID: b.ID, Content: text("hi"), Recipients: []Recipient{{ChatID: "42"}}})
		e.worker.RunOnce(t.Context())
		rs := responses.Of(e.sends.Responses(t.Context(), storetest.TenantA, res.Message.ID), res.Deliveries[0].ID)
		if len(rs) != 1 || rs[0].Source != "Telegram" || rs[0].HttpStatus != status || !strings.Contains(rs[0].Body, part) {
			t.Fatalf("responses = %v", rs)
		}
		if strings.Contains(rs[0].Body, b.Token) && b.Token != "" {
			t.Error("the token is stored")
		}
	}
	check(200, `"message_id"`)
	e.api.fail("sendMessage", 403, "Forbidden: bot was blocked by the user", "")
	check(403, "blocked by the user")
}
