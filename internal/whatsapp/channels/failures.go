package channels

import (
	"fmt"
	"regexp"
	"strconv"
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

// templateMissing holds the codes of a template WhatsApp cannot find by its
// name and language for the sending number. Deleted in Meta is the usual
// cause; Qontak goes on listing such a template as approved.
var templateMissing = map[int]bool{
	132001: true, // Meta: template name does not exist in the translation
}

// metaCode is how Meta opens an error's text: "(#132001) Template name...".
// Qontak's broadcast log gives the text alone.
var metaCode = regexp.MustCompile(`^\(#(\d{1,9})\)\s*`)

// FailureReason words a failed status for the person reading it. A number
// that cannot get WhatsApp messages is said so plainly, ahead of the
// provider's own text and code, so a report or a webhook needs no table of
// codes to tell it from a passing failure. With code 0, the code is read from
// the text when Meta's text opens with it.
func FailureReason(code int, text string) string {
	text = strings.TrimSpace(text)
	if m := metaCode.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		if code == 0 {
			code = n
		}
		if code == n {
			// Said once, at the end.
			text = text[len(m[0]):]
		}
	}
	lead := ""
	switch {
	case notOnWhatsApp[code]:
		lead = "Not on WhatsApp: this number cannot receive WhatsApp messages"
	case windowClosed[code]:
		lead = "Outside the 24-hour window: send an approved template instead"
	case templateMissing[code]:
		lead = "Template not found: WhatsApp has no approved template with this name and language for this number. " +
			"It may have been deleted in Meta; create it again or choose another"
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
