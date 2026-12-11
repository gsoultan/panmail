// Package tracking mints and verifies the open/click links embedded in
// outgoing mail.
package tracking

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"hash"
	"net/url"
	"strings"
	"sync"
)

var (
	ErrMissingSignature = errors.New("tracking link is not signed")
	ErrBadSignature     = errors.New("tracking link signature does not match")
	ErrUnsupportedURL   = errors.New("tracking target must be an http or https URL")
	ErrNoKey            = errors.New("tracking signer has no key")
)

// SignatureParam is the query parameter carrying the signature.
const SignatureParam = "sig"

// Link describes what a tracking URL asserts.
type Link struct {
	Kind      string // "open" or "click"
	TenantID  string
	MessageID string
	Recipient string
	TargetURL string // click links only
}

// Signer signs and verifies tracking links.
//
// Without a signature anyone can record opens and clicks for any tenant and
// message, and a click link becomes an open redirect on the very domain
// recipients are taught to trust. The signature covers the target URL, so the
// redirect can only go where this server said it could.
// The key is swappable because a link has to verify under the key that signed
// it, and on a fresh install the key does not exist until the setup wizard
// generates one. A signer built before setup and never updated goes on signing
// with whatever it started with, while the next restart reads the real key from
// the config file and rejects every link already sitting in a recipient's inbox
// — permanently, because those messages are delivered and cannot be reissued.
//
// So setup swaps the key in here, exactly as it swaps the token maker, and every
// holder of this pointer follows it.
type Signer struct {
	mu  sync.RWMutex
	key *signingKey
}

// signingKey is a key with a pool of HMACs already keyed with it.
//
// Every tracked link in every message is signed, so a message with fifty
// links to a hundred recipients is five thousand signatures. hmac.New for each
// one was most of the allocations in rewriting a body; a keyed HMAC is reset
// and reused instead. The pool belongs to the key, so a swapped key can never
// be signed with a stale HMAC.
type signingKey struct {
	key  []byte
	macs sync.Pool
}

// macState is one pooled HMAC with the scratch it writes through.
type macState struct {
	h   hash.Hash
	buf []byte
	sum [sha256.Size]byte // Sum's destination: a caller's array would escape through the interface
}

func newSigningKey(key []byte) *signingKey {
	k := &signingKey{key: key}
	k.macs.New = func() any {
		return &macState{h: hmac.New(sha256.New, key)}
	}
	return k
}

func NewSigner(key []byte) *Signer {
	return &Signer{key: newSigningKey(key)}
}

// DeriveKey turns the instance's symmetric key into the tracking key.
//
// Both the startup path and the setup wizard call this, so there is one
// definition of the derivation rather than two that can drift apart.
func DeriveKey(symmetricKey string) []byte {
	sum := sha256.Sum256([]byte("panmail-tracking-v1:" + symmetricKey))
	return sum[:]
}

// SetKey installs the key used from now on.
func (s *Signer) SetKey(key []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key = newSigningKey(key)
}

// HasKey reports whether this signer can produce a signature that will still
// verify after a restart. Callers must not mint links when it is false.
func (s *Signer) HasKey() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.key.key) > 0
}

// mac writes the link's HMAC into sum.
func (s *Signer) mac(link Link, sum *[sha256.Size]byte) error {
	s.mu.RLock()
	k := s.key
	s.mu.RUnlock()
	if len(k.key) == 0 {
		return ErrNoKey
	}

	m := k.macs.Get().(*macState)
	m.h.Reset()
	m.buf = appendCanonical(m.buf[:0], link)
	m.h.Write(m.buf)
	m.h.Sum(m.sum[:0])
	*sum = m.sum
	k.macs.Put(m)
	return nil
}

// Sign returns the signature for a link, or "" if this signer has no key.
func (s *Signer) Sign(link Link) string {
	var sum [sha256.Size]byte
	if err := s.mac(link, &sum); err != nil {
		return ""
	}
	var out [signatureLen]byte
	base64.RawURLEncoding.Encode(out[:], sum[:])
	return string(out[:])
}

// signatureLen is the encoded length of a signature: unpadded base64 of a
// SHA-256 sum, 43 characters.
const signatureLen = (sha256.Size*8 + 5) / 6

// Verify checks a signature against a link.
func (s *Signer) Verify(link Link, signature string) error {
	if signature == "" {
		return ErrMissingSignature
	}

	provided, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return ErrBadSignature
	}

	var sum [sha256.Size]byte
	if err := s.mac(link, &sum); err != nil {
		return err
	}
	if !hmac.Equal(provided, sum[:]) {
		return ErrBadSignature
	}
	return nil
}

// canonical renders a link as an unambiguous string. Fields are separated by a
// byte that cannot appear in any of them, so no combination of values can be
// rearranged into another valid link.
func canonical(link Link) string {
	return string(appendCanonical(nil, link))
}

// appendCanonical appends canonical(link) to b.
func appendCanonical(b []byte, link Link) []byte {
	b = append(b, link.Kind...)
	b = append(b, 0)
	b = append(b, link.TenantID...)
	b = append(b, 0)
	b = append(b, link.MessageID...)
	b = append(b, 0)
	b = append(b, link.Recipient...)
	b = append(b, 0)
	return append(b, link.TargetURL...)
}

// ValidateTarget rejects redirect targets that are not ordinary web links.
//
// Signing already prevents an outsider choosing the destination, so this is
// about what a tenant may put in their own templates: a "javascript:" or
// "data:" destination reached through a link on the gateway's domain is a
// phishing primitive regardless of who authored it.
func ValidateTarget(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ErrUnsupportedURL
	}

	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return ErrUnsupportedURL
	}

	if parsed.Host == "" {
		return ErrUnsupportedURL
	}
	return nil
}
