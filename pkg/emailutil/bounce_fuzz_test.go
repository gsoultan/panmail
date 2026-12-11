package emailutil

import (
	"strings"
	"testing"
)

// Provider error strings are whatever the remote server said. Classifying one
// must not panic, and must not depend on the address quoted in it.
func FuzzClassifyError(f *testing.F) {
	for _, s := range []string{
		"550 5.1.1 <someone@example.com>: Recipient address rejected: User unknown",
		"421 4.7.0 Try again later",
		"535 5.7.8 Authentication credentials invalid",
		"dial tcp: lookup mx.example.com: no such host",
		"452 4.2.2 Mailbox full",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := ClassifyError(s)
		// The address is stripped before classifying, so another address in
		// the same place cannot change the verdict.
		if strings.Contains(s, "someone@example.com") {
			other := ClassifyError(strings.ReplaceAll(s, "someone@example.com", "other@example.org"))
			if other != got {
				t.Fatalf("classification depends on the quoted address: %+v vs %+v", got, other)
			}
		}
	})
}
