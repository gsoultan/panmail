package entities

// ErrorCode is the gateway's name for why an FCM call did not succeed. It is
// stored as a small number and shown as the name FCM uses, so the report
// reads in FCM's vocabulary while the database keeps two bytes.
//
// Two codes share FCM's name INVALID_ARGUMENT: FCM uses it both for a token
// that is not a token and for a message it will not accept, and those blame
// different things. The gateway tells them apart by the field FCM names.
type ErrorCode int16

const (
	CodeNone ErrorCode = iota
	CodeUnregistered
	CodeInvalidToken
	CodeInvalidArgument
	CodeSenderIDMismatch
	CodeQuotaExceeded
	CodeUnavailable
	CodeInternal
	CodeThirdPartyAuth
	CodeUnspecified
	CodeUnauthenticated
	CodePermissionDenied
	CodeProjectNotFound
	CodeNetwork
	CodeOther
	CodeKnownInvalid

	// NumErrorCodes bounds the counters' second dimension.
	NumErrorCodes = 16
)

// Blame says who an error is about.
type Blame string

const (
	BlameNone     Blame = ""
	BlameToken    Blame = "token"
	BlameMessage  Blame = "message"
	BlameFCM      Blame = "fcm"
	BlameProvider Blame = "provider"
)

var codeNames = [NumErrorCodes]string{
	CodeNone:             "",
	CodeUnregistered:     "UNREGISTERED",
	CodeInvalidToken:     "INVALID_ARGUMENT",
	CodeInvalidArgument:  "INVALID_ARGUMENT",
	CodeSenderIDMismatch: "SENDER_ID_MISMATCH",
	CodeQuotaExceeded:    "QUOTA_EXCEEDED",
	CodeUnavailable:      "UNAVAILABLE",
	CodeInternal:         "INTERNAL",
	CodeThirdPartyAuth:   "THIRD_PARTY_AUTH_ERROR",
	CodeUnspecified:      "UNSPECIFIED_ERROR",
	CodeUnauthenticated:  "UNAUTHENTICATED",
	CodePermissionDenied: "PERMISSION_DENIED",
	CodeProjectNotFound:  "NOT_FOUND",
	CodeNetwork:          "NETWORK_ERROR",
	CodeOther:            "OTHER",
	CodeKnownInvalid:     "KNOWN_INVALID_TOKEN",
}

var codeBlame = [NumErrorCodes]Blame{
	CodeUnregistered:     BlameToken,
	CodeInvalidToken:     BlameToken,
	CodeKnownInvalid:     BlameToken,
	CodeInvalidArgument:  BlameMessage,
	CodeQuotaExceeded:    BlameFCM,
	CodeUnavailable:      BlameFCM,
	CodeInternal:         BlameFCM,
	CodeUnspecified:      BlameFCM,
	CodeNetwork:          BlameFCM,
	CodeOther:            BlameFCM,
	CodeSenderIDMismatch: BlameProvider,
	CodeThirdPartyAuth:   BlameProvider,
	CodeUnauthenticated:  BlameProvider,
	CodePermissionDenied: BlameProvider,
	CodeProjectNotFound:  BlameProvider,
}

var codeText = [NumErrorCodes]string{
	CodeUnregistered:     "The app was uninstalled or the token expired. FCM will not accept this token again.",
	CodeInvalidToken:     "Not a valid FCM registration token.",
	CodeInvalidArgument:  "FCM refused the message: a field is missing, malformed, or the payload is over 4 KB.",
	CodeSenderIDMismatch: "The token belongs to a different Firebase project than this provider.",
	CodeQuotaExceeded:    "FCM's sending quota was exceeded. Retried.",
	CodeUnavailable:      "FCM was unavailable. Retried.",
	CodeInternal:         "FCM had an internal error. Retried.",
	CodeThirdPartyAuth:   "FCM could not reach APNs or Web Push with this project's certificate or key.",
	CodeUnspecified:      "FCM gave no reason. Retried.",
	CodeUnauthenticated:  "The service account's OAuth token was refused.",
	CodePermissionDenied: "The service account is not allowed to send for this project, or the FCM API is turned off.",
	CodeProjectNotFound:  "FCM does not know this Firebase project.",
	CodeNetwork:          "FCM could not be reached or did not answer in time. Retried.",
	CodeKnownInvalid:     "FCM already reported this token as dead; it was not called again.",
	CodeOther:            "FCM answered in a way panmail does not recognise; see the message.",
}

// Name is the code as FCM spells it.
func (c ErrorCode) Name() string {
	if c < 0 || int(c) >= NumErrorCodes {
		return ""
	}
	return codeNames[c]
}

// Blame is who the code is about.
func (c ErrorCode) Blame() Blame {
	if c < 0 || int(c) >= NumErrorCodes {
		return BlameNone
	}
	return codeBlame[c]
}

// Text explains the code for a person. Empty for CodeOther, whose text is
// FCM's own and stored with the delivery.
func (c ErrorCode) Text() string {
	if c < 0 || int(c) >= NumErrorCodes {
		return ""
	}
	return codeText[c]
}

// CodesNamed returns every code FCM spells name, for a filter on the report.
func CodesNamed(name string) []ErrorCode {
	var out []ErrorCode
	for i, n := range codeNames {
		if i != 0 && n == name {
			out = append(out, ErrorCode(i))
		}
	}
	return out
}
