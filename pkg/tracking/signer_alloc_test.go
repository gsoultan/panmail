package tracking

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"testing"

	"github.com/gsoultan/panmail/pkg/allocbudget"
)

var budgetLink = Link{
	Kind: "click", TenantID: "tenant-1", MessageID: "msg-1",
	Recipient: "someone@example.com", TargetURL: "https://example.com/offer?id=42",
}

// Every tracked link of every recipient is signed. hmac.New per signature
// was 11 allocations; a pooled, keyed HMAC leaves only the returned string.
func TestSigningALinkStaysWithinItsAllocationBudget(t *testing.T) {
	s := NewSigner(DeriveKey("budget"))
	allocbudget.Check(t, "signing a link", 1, func() { _ = s.Sign(budgetLink) })
}

// Pooling must not change a single signature: links already in inboxes have
// to keep verifying.
func TestAPooledSignatureIsTheHMACOfTheCanonicalLink(t *testing.T) {
	key := DeriveKey("budget")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.Join([]string{
		budgetLink.Kind, budgetLink.TenantID, budgetLink.MessageID,
		budgetLink.Recipient, budgetLink.TargetURL,
	}, "\x00")))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	s := NewSigner(key)
	for range 3 { // the second and third come from the pool
		if got := s.Sign(budgetLink); got != want {
			t.Fatalf("Sign = %s, want %s", got, want)
		}
	}
}

// A swapped key signs with the new key at once, never with an HMAC pooled
// under the old one.
func TestASwappedKeyIsNeverSignedWithAPooledOldOne(t *testing.T) {
	s := NewSigner(DeriveKey("old"))
	old := s.Sign(budgetLink)
	s.SetKey(DeriveKey("new"))
	if s.Sign(budgetLink) == old {
		t.Fatal("signed with the old key after SetKey")
	}
	if err := NewSigner(DeriveKey("new")).Verify(budgetLink, s.Sign(budgetLink)); err != nil {
		t.Fatalf("signature under the new key did not verify: %v", err)
	}
}

func TestConcurrentSignaturesAgree(t *testing.T) {
	s := NewSigner(DeriveKey("budget"))
	want := s.Sign(budgetLink)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 200 {
				if got := s.Sign(budgetLink); got != want {
					t.Errorf("concurrent Sign = %s, want %s", got, want)
					return
				}
			}
		})
	}
	wg.Wait()
}
