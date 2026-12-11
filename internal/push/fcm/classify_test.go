package fcm

import (
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
)

func fcmError(status int, grpc, code, msg string) []byte {
	b := `{"error":{"code":` + itoa(status) + `,"message":"` + msg + `","status":"` + grpc + `"`
	if code != "" {
		b += `,"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"` + code + `"}]`
	}
	return []byte(b + `}}`)
}

func itoa(n int) string {
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       []byte
		retryAfter string
		outcome    entities.Outcome
		code       entities.ErrorCode
		cred       bool
		after      time.Duration
	}{
		{"accepted", 200, []byte(`{"name":"projects/p/messages/0:1"}`), "", entities.OutcomeAccepted, entities.CodeNone, false, 0},
		{"unregistered", 404, fcmError(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found."), "", entities.OutcomeInvalidToken, entities.CodeUnregistered, false, 0},
		{"bad token", 400, fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "The registration token is not a valid FCM registration token"), "", entities.OutcomeInvalidToken, entities.CodeInvalidToken, false, 0},
		{"bad token field", 400, fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "Invalid value at 'message.token' (TYPE_STRING)"), "", entities.OutcomeInvalidToken, entities.CodeInvalidToken, false, 0},
		{"bad message", 400, fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "Invalid JSON payload received. Unknown name foo"), "", entities.OutcomeRejected, entities.CodeInvalidArgument, false, 0},
		{"sender mismatch", 403, fcmError(403, "PERMISSION_DENIED", "SENDER_ID_MISMATCH", "SenderId mismatch"), "", entities.OutcomeProviderError, entities.CodeSenderIDMismatch, true, 0},
		{"apns auth", 401, fcmError(401, "UNAUTHENTICATED", "THIRD_PARTY_AUTH_ERROR", "Auth error from APNS"), "", entities.OutcomeProviderError, entities.CodeThirdPartyAuth, true, 0},
		{"quota", 429, fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED", "Quota exceeded"), "120", entities.OutcomeRetrying, entities.CodeQuotaExceeded, false, 2 * time.Minute},
		{"unavailable", 503, fcmError(503, "UNAVAILABLE", "UNAVAILABLE", "busy"), "", entities.OutcomeRetrying, entities.CodeUnavailable, false, 0},
		{"internal", 500, fcmError(500, "INTERNAL", "INTERNAL", "oops"), "", entities.OutcomeRetrying, entities.CodeInternal, false, 0},
		{"oauth refused", 401, fcmError(401, "UNAUTHENTICATED", "", "Request had invalid authentication credentials."), "", entities.OutcomeRetrying, entities.CodeUnauthenticated, true, 0},
		{"no permission", 403, fcmError(403, "PERMISSION_DENIED", "", "Permission denied"), "", entities.OutcomeProviderError, entities.CodePermissionDenied, true, 0},
		{"no project", 404, fcmError(404, "NOT_FOUND", "", "Project not found"), "", entities.OutcomeProviderError, entities.CodeProjectNotFound, true, 0},
		{"bare 429", 429, nil, "99999", entities.OutcomeRetrying, entities.CodeQuotaExceeded, false, time.Hour},
		{"bare 502", 502, []byte("<html>bad gateway</html>"), "", entities.OutcomeRetrying, entities.CodeUnavailable, false, 0},
		{"odd status", 418, nil, "", entities.OutcomeRejected, entities.CodeOther, false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Classify(c.status, c.body, c.retryAfter)
			if v.Outcome != c.outcome || v.Code != c.code || v.CredentialError != c.cred || v.RetryAfter != c.after {
				t.Errorf("got %+v, want outcome %v code %v cred %v after %v", v, c.outcome, c.code, c.cred, c.after)
			}
		})
	}
	if v := Classify(200, []byte(`{"name": "projects/p/messages/42"}`), ""); string(v.MessageID) != "projects/p/messages/42" {
		t.Errorf("message id = %q", v.MessageID)
	}
}

func TestErrorMessage(t *testing.T) {
	got := ErrorMessage(fcmError(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found."))
	if string(got) != "Requested entity was not found." {
		t.Errorf("ErrorMessage = %q", got)
	}
}

func TestClassifyDoesNotAllocate(t *testing.T) {
	bodies := [][]byte{
		[]byte(`{"name":"projects/p/messages/0:1"}`),
		fcmError(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found."),
		fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "The registration token is not a valid FCM registration token"),
		fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED", "Quota exceeded"),
	}
	statuses := []int{200, 404, 400, 429}
	for i, b := range bodies {
		if n := testing.AllocsPerRun(200, func() { _ = Classify(statuses[i], b, "30") }); n != 0 {
			t.Errorf("Classify(%d) allocates %v times", statuses[i], n)
		}
	}
}

func BenchmarkClassify(b *testing.B) {
	body := fcmError(404, "NOT_FOUND", "UNREGISTERED", "Requested entity was not found.")
	b.ReportAllocs()
	for b.Loop() {
		_ = Classify(404, body, "")
	}
}

func FuzzClassify(f *testing.F) {
	f.Add(200, []byte(`{"name":"x"}`), "")
	f.Add(404, fcmError(404, "NOT_FOUND", "UNREGISTERED", "gone"), "10")
	f.Add(400, []byte(`{"errorCode": "INVALID_ARGUMENT" "message.token"`), "x")
	f.Add(503, []byte(`"errorCode":`), "-1")
	f.Fuzz(func(t *testing.T, status int, body []byte, retryAfter string) {
		v := Classify(status, body, retryAfter)
		if v.Outcome == entities.OutcomeUnspecified || v.Outcome == entities.OutcomeQueued {
			t.Fatalf("no verdict for %d %q", status, body)
		}
		if v.RetryAfter < 0 || v.RetryAfter > time.Hour {
			t.Fatalf("retry after %v", v.RetryAfter)
		}
		if int(v.Code) >= entities.NumErrorCodes {
			t.Fatalf("code %v out of range", v.Code)
		}
	})
}
