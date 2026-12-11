package usecases

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// The key is parsed when the sender is built, not on every signature. gsmail
// parses a PEM key inside SignDKIM, which runs once per recipient; a parsed
// crypto.Signer it uses as it is. TestAMessagePanmailSignsVerifies covers that
// the parsed key still produces a signature receivers accept.
func TestTheDKIMKeyIsParsedOncePerSender(t *testing.T) {
	pemKey, _ := newSigningKeyPEM(t)
	if _, ok := dkimSigningKey(pemKey).(crypto.Signer); !ok {
		t.Fatalf("a PKCS#1 key was not parsed into a signer")
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if _, ok := dkimSigningKey(pkcs8).(crypto.Signer); !ok {
		t.Fatalf("a PKCS#8 key was not parsed into a signer")
	}
}

// A key that will not parse is passed through untouched, so the failure still
// surfaces at signing time as a refused send -- not as mail quietly going out
// unsigned because the parse here gave up.
func TestAnUnparseableDKIMKeyIsLeftForGsmailToRefuse(t *testing.T) {
	for _, bad := range []string{"not a key", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"} {
		if got, ok := dkimSigningKey(bad).(string); !ok || got != bad {
			t.Errorf("dkimSigningKey(%q) = %#v, want the input back", bad, dkimSigningKey(bad))
		}
	}
}
