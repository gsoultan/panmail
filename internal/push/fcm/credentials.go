package fcm

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// Credentials is a Google service account, as the JSON key file Firebase
// downloads describes it.
type Credentials struct {
	ProjectID   string
	ClientEmail string
	KeyID       string
	key         *rsa.PrivateKey
}

// serviceAccountFile is the part of the key file panmail reads. The file's
// token_uri is deliberately not read: the token is always minted at Google's
// endpoint, so a crafted key file cannot point the gateway's request, with a
// signed assertion in it, at a host of its choosing.
type serviceAccountFile struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
}

// ErrNotServiceAccount is returned for JSON that is not a service account
// key: an OAuth client file, a google-services.json, or anything else.
var ErrNotServiceAccount = errors.New(
	"this is not a service account key: download one from Firebase console → Project settings → Service accounts → Generate new private key")

// maxCredentialsBytes bounds a key file. Real ones are about 2.3 KB.
const maxCredentialsBytes = 16 << 10

// ParseCredentials reads a service account key file.
func ParseCredentials(raw string) (*Credentials, error) {
	if len(raw) > maxCredentialsBytes {
		return nil, fmt.Errorf("the service account JSON is over %d bytes", maxCredentialsBytes)
	}
	var f serviceAccountFile
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, fmt.Errorf("the service account is not valid JSON: %w", err)
	}
	if f.Type != "service_account" || f.ClientEmail == "" || f.PrivateKey == "" {
		return nil, ErrNotServiceAccount
	}
	if !validProjectID(strings.TrimSpace(f.ProjectID)) {
		return nil, errors.New("the service account's project_id is missing or not a Google Cloud project id")
	}
	key, err := parsePrivateKey(f.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &Credentials{
		ProjectID:   strings.TrimSpace(f.ProjectID),
		ClientEmail: strings.TrimSpace(f.ClientEmail),
		KeyID:       strings.TrimSpace(f.PrivateKeyID),
		key:         key,
	}, nil
}

func parsePrivateKey(p string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		return nil, errors.New("the service account's private_key is not a PEM block")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("the service account's private key is not an RSA key")
		}
		return rk, nil
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the service account's private key could not be read")
	}
	return k, nil
}

// validProjectID admits Google Cloud project ids, including the older
// domain-scoped form (example.com:project). The id goes into the send URL's
// path, so nothing else is let through.
func validProjectID(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}
