package fcm

import (
	"bytes"
	"net/http"
	"strconv"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
)

// Verdict is what one FCM answer means.
type Verdict struct {
	Outcome entities.Outcome
	Code    entities.ErrorCode
	// RetryAfter is FCM's Retry-After, when it sent one.
	RetryAfter time.Duration
	// MessageID is FCM's name for an accepted message. It aliases the
	// response buffer: copy it before the buffer goes back to its pool.
	MessageID []byte
	// CredentialError reports an error that blames the provider's
	// credentials, which counts toward marking it unhealthy.
	CredentialError bool
}

// The byte patterns the classifier looks for. Package-level so matching them
// allocates nothing.
var (
	keyName       = []byte(`"name"`)
	keyErrorCode  = []byte(`"errorCode"`)
	keyStatus     = []byte(`"status"`)
	fieldToken    = []byte(`message.token`)
	phraseRegTok  = []byte(`registration token`)
	codeUnreg     = []byte(`UNREGISTERED`)
	codeInvArg    = []byte(`INVALID_ARGUMENT`)
	codeSender    = []byte(`SENDER_ID_MISMATCH`)
	codeQuota     = []byte(`QUOTA_EXCEEDED`)
	codeUnavail   = []byte(`UNAVAILABLE`)
	codeInternal  = []byte(`INTERNAL`)
	codeThirdAuth = []byte(`THIRD_PARTY_AUTH_ERROR`)
	codeUnspec    = []byte(`UNSPECIFIED_ERROR`)
	statusPerm    = []byte(`PERMISSION_DENIED`)
	statusUnauth  = []byte(`UNAUTHENTICATED`)
	statusNotFnd  = []byte(`NOT_FOUND`)
	statusResExh  = []byte(`RESOURCE_EXHAUSTED`)
)

// Classify reads an FCM HTTP v1 answer. It does not allocate: it matches the
// body against fixed byte patterns rather than decoding it, and the returned
// MessageID is a slice of body.
//
// FCM's own errorCode (in details[].errorCode) decides when it is present;
// the HTTP status and the gRPC status name decide when it is not, as for an
// OAuth failure, which never carries one.
func Classify(status int, body []byte, retryAfter string) Verdict {
	if status >= 200 && status < 300 {
		return Verdict{Outcome: entities.OutcomeAccepted, MessageID: stringValue(body, keyName)}
	}

	v := Verdict{RetryAfter: parseRetryAfter(retryAfter)}
	code := stringValue(body, keyErrorCode)

	switch {
	case bytes.Equal(code, codeUnreg):
		v.Outcome, v.Code = entities.OutcomeInvalidToken, entities.CodeUnregistered
	case bytes.Equal(code, codeInvArg):
		if bytes.Contains(body, fieldToken) || bytes.Contains(body, phraseRegTok) {
			v.Outcome, v.Code = entities.OutcomeInvalidToken, entities.CodeInvalidToken
		} else {
			v.Outcome, v.Code = entities.OutcomeRejected, entities.CodeInvalidArgument
		}
	case bytes.Equal(code, codeSender):
		v.Outcome, v.Code, v.CredentialError = entities.OutcomeProviderError, entities.CodeSenderIDMismatch, true
	case bytes.Equal(code, codeThirdAuth):
		v.Outcome, v.Code, v.CredentialError = entities.OutcomeProviderError, entities.CodeThirdPartyAuth, true
	case bytes.Equal(code, codeQuota):
		v.Outcome, v.Code = entities.OutcomeRetrying, entities.CodeQuotaExceeded
	case bytes.Equal(code, codeUnavail):
		v.Outcome, v.Code = entities.OutcomeRetrying, entities.CodeUnavailable
	case bytes.Equal(code, codeInternal):
		v.Outcome, v.Code = entities.OutcomeRetrying, entities.CodeInternal
	case bytes.Equal(code, codeUnspec):
		v.Outcome, v.Code = entities.OutcomeRetrying, entities.CodeUnspecified
	default:
		v.Outcome, v.Code, v.CredentialError = byStatus(status, stringValue(body, keyStatus))
	}
	return v
}

// byStatus classifies an answer that carried no FCM errorCode.
func byStatus(status int, grpcStatus []byte) (entities.Outcome, entities.ErrorCode, bool) {
	switch {
	case status == http.StatusUnauthorized || bytes.Equal(grpcStatus, statusUnauth):
		// The OAuth token was refused. Usually it expired between the check
		// and the call; the token is dropped and the delivery retried. It
		// still counts against the provider, because one that keeps failing
		// here has a revoked key.
		return entities.OutcomeRetrying, entities.CodeUnauthenticated, true
	case status == http.StatusForbidden || bytes.Equal(grpcStatus, statusPerm):
		return entities.OutcomeProviderError, entities.CodePermissionDenied, true
	case status == http.StatusNotFound || bytes.Equal(grpcStatus, statusNotFnd):
		// A 404 without UNREGISTERED is the project, not the token.
		return entities.OutcomeProviderError, entities.CodeProjectNotFound, true
	case status == http.StatusTooManyRequests || bytes.Equal(grpcStatus, statusResExh):
		return entities.OutcomeRetrying, entities.CodeQuotaExceeded, false
	case status == http.StatusBadRequest:
		return entities.OutcomeRejected, entities.CodeInvalidArgument, false
	case status >= 500:
		return entities.OutcomeRetrying, entities.CodeUnavailable, false
	}
	return entities.OutcomeRejected, entities.CodeOther, false
}

// stringValue finds `"key"` in body and returns the JSON string after its
// colon, without its quotes. Nil when the key is absent or its value is not a
// simple string. FCM's names and codes contain no escapes, so none are
// decoded; a value that has one ends at the backslash, which is harmless for a
// comparison and for a message name.
func stringValue(body, key []byte) []byte {
	i := bytes.Index(body, key)
	if i < 0 {
		return nil
	}
	rest := body[i+len(key):]
	j := 0
	for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\n' || rest[j] == '\r') {
		j++
	}
	if j >= len(rest) || rest[j] != ':' {
		return nil
	}
	j++
	for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\n' || rest[j] == '\r') {
		j++
	}
	if j >= len(rest) || rest[j] != '"' {
		return nil
	}
	j++
	start := j
	for j < len(rest) && rest[j] != '"' && rest[j] != '\\' {
		j++
	}
	if j >= len(rest) {
		return nil
	}
	return rest[start:j]
}

// maxRetryAfter caps how far FCM can push an attempt out.
const maxRetryAfter = time.Hour

// parseRetryAfter reads a Retry-After in seconds. FCM does not send the HTTP
// date form; anything but a number reads as none.
func parseRetryAfter(s string) time.Duration {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0
	}
	d := time.Duration(n) * time.Second
	return min(d, maxRetryAfter)
}

var keyMessage = []byte(`"message"`)

// ErrorMessage returns FCM's own explanation from an error answer, or nil.
// Like MessageID it aliases body.
func ErrorMessage(body []byte) []byte {
	return stringValue(body, keyMessage)
}
