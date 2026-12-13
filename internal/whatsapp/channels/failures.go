package channels

import (
	"fmt"
	"strings"
)

// notOnWhatsApp holds the error codes that mean the number cannot get the
// message at all: it has no WhatsApp account, or WhatsApp will not deliver
// to it. Meta's codes come through Qontak too, which relays WhatsApp's own.
var notOnWhatsApp = map[int]bool{
	131026: true, // Meta: message undeliverable (no WhatsApp, old app, or terms not accepted)
	63003:  true, // Twilio: channel could not find the To address
	63024:  true, // Twilio: invalid message recipient
}

// windowClosed holds the codes of a free message sent after the customer's
// 24-hour window.
var windowClosed = map[int]bool{
	131047: true, // Meta: re-engagement message
	63016:  true, // Twilio: outside the allowed window
}

// FailureReason words a failed status for the person reading it. A number
// that cannot get WhatsApp messages is said so plainly, ahead of the
// provider's own text and code, so a report or a webhook needs no table of
// codes to tell it from a passing failure.
func FailureReason(code int, text string) string {
	text = strings.TrimSpace(text)
	lead := ""
	switch {
	case notOnWhatsApp[code]:
		lead = "Not on WhatsApp: this number cannot receive WhatsApp messages"
	case windowClosed[code]:
		lead = "Outside the 24-hour window: send an approved template instead"
	}
	switch {
	case lead != "" && text != "":
		return fmt.Sprintf("%s. %s (code %d)", lead, text, code)
	case lead != "":
		return fmt.Sprintf("%s (code %d)", lead, code)
	case code != 0 && text != "":
		return fmt.Sprintf("%s (code %d)", text, code)
	case code != 0:
		return fmt.Sprintf("error code %d", code)
	}
	return text
}
