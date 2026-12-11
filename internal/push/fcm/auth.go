package fcm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// GoogleTokenURL is where every access token is minted.
const GoogleTokenURL = "https://oauth2.googleapis.com/token"

// messagingScope is the one scope FCM sends need.
const messagingScope = "https://www.googleapis.com/auth/firebase.messaging"

// refreshAhead is how long before expiry a token is replaced. A send never
// waits for a token unless there is none at all.
const refreshAhead = 5 * time.Minute

// TokenSource mints and caches OAuth access tokens for one service account.
//
// A token is fetched synchronously only when none is held or the held one has
// expired. Within refreshAhead of expiry, the current token keeps being used
// while one background request, bounded by a timeout, replaces it.
type TokenSource struct {
	creds    *Credentials
	client   *http.Client
	tokenURL string
	now      func() time.Time

	mu         sync.Mutex
	token      string
	expiry     time.Time
	refreshing bool
}

// NewTokenSource builds a source. tokenURL is GoogleTokenURL outside tests.
func NewTokenSource(creds *Credentials, client *http.Client, tokenURL string) *TokenSource {
	return &TokenSource{creds: creds, client: client, tokenURL: tokenURL, now: time.Now}
}

// Token returns a valid access token.
func (s *TokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	now := s.now()
	if s.token != "" && now.Before(s.expiry) {
		tok := s.token
		if s.expiry.Sub(now) < refreshAhead && !s.refreshing {
			s.refreshing = true
			go s.refreshInBackground()
		}
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()

	tok, exp, err := s.fetch(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.token, s.expiry = tok, exp
	s.mu.Unlock()
	return tok, nil
}

// Invalidate drops the held token, after FCM refused it.
func (s *TokenSource) Invalidate() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
}

// refreshInBackground replaces a token that is about to expire. It lives at
// most as long as one token request: there is nothing for it to wait on
// after that, so it cannot outlive the gateway's shutdown by more.
func (s *TokenSource) refreshInBackground() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, exp, err := s.fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshing = false
	if err == nil {
		s.token, s.expiry = tok, exp
	}
}

// maxTokenResponse bounds the token endpoint's answer.
const maxTokenResponse = 64 << 10

func (s *TokenSource) fetch(ctx context.Context) (string, time.Time, error) {
	now := s.now()
	assertion, err := s.assertion(now)
	if err != nil {
		return "", time.Time{}, err
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("could not reach Google's token endpoint: %w", err)
	}
	defer drainClose(resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("reading Google's token answer: %w", err)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		reason := out.Description
		if reason == "" {
			reason = out.Error
		}
		if reason == "" {
			reason = resp.Status
		}
		return "", time.Time{}, &AuthError{Reason: reason}
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	return out.AccessToken, now.Add(time.Duration(out.ExpiresIn) * time.Second), nil
}

// AuthError is Google refusing the service account: a deleted or disabled
// key, or a clock far enough off that the assertion is not yet valid.
type AuthError struct{ Reason string }

func (e *AuthError) Error() string {
	return "Google refused the service account: " + e.Reason
}

// IsAuthError reports whether err is Google refusing the credentials, which
// blames the provider rather than FCM.
func IsAuthError(err error) bool {
	var a *AuthError
	return errors.As(err, &a)
}

// assertion is the signed JWT exchanged for an access token.
func (s *TokenSource) assertion(now time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.creds.KeyID})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iss":   s.creds.ClientEmail,
		"scope": messagingScope,
		"aud":   GoogleTokenURL,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.creds.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("signing the token request: %w", err)
	}
	return signing + "." + enc.EncodeToString(sig), nil
}
