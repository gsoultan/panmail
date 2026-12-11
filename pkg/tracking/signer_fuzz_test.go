package tracking

import "testing"

// Whatever a link carries, its own signature verifies and a changed field
// does not; and no input to Verify or VerifyBounceRef panics.
func FuzzSignAndVerify(f *testing.F) {
	f.Add("click", "tenant-1", "msg-1", "someone@example.com", "https://example.com/?a=1", "sig")
	f.Add("", "", "", "", "", "")
	f.Add("open", "t\x00", "m", "r", "", "pb1.msg.abc")
	s := NewSigner(DeriveKey("fuzz"))
	f.Fuzz(func(t *testing.T, kind, tenant, message, recipient, target, garbage string) {
		link := Link{Kind: kind, TenantID: tenant, MessageID: message, Recipient: recipient, TargetURL: target}
		sig := s.Sign(link)
		if err := s.Verify(link, sig); err != nil {
			t.Fatalf("a link's own signature did not verify: %v", err)
		}
		changed := link
		changed.TargetURL += "x"
		if s.Verify(changed, sig) == nil {
			t.Fatal("a signature verified for a different target")
		}
		_ = s.Verify(link, garbage)
		_, _ = s.VerifyBounceRef(garbage, tenant, recipient)
	})
}
