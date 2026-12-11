package usecases

import (
	"crypto"
	"crypto/x509"
	"encoding/pem"
)

// dkimSigningKey parses a DKIM private key once, for the life of the sender it
// is built into.
//
// gsmail accepts the key as PEM and parses it inside SignDKIM, which runs for
// every copy: one per recipient. Parsing an RSA-2048 key is 167us and 70
// allocations, about an eighth of the signature it precedes, and the answer is
// the same every time. The sender is cached per config fingerprint, so a
// rotated key still produces a new sender and is parsed again then.
//
// A key this cannot parse is handed over as it was, so gsmail reports the
// failure at signing time exactly as it did before rather than this quietly
// sending unsigned mail.
func dkimSigningKey(pemKey string) any {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return pemKey
	}
	var parsed any
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	default:
		return pemKey
	}
	if err != nil {
		return pemKey
	}
	signer, ok := parsed.(crypto.Signer)
	if !ok {
		return pemKey
	}
	return signer
}
