package channels

import "time"

// Inbound is what one webhook call from Meta or Twilio said, in the same
// shape for both. Qontak's webhooks are read by the qontak-sdk event package.
type Inbound struct {
	Messages  []InMessage
	Statuses  []StatusUpdate
	Templates []TemplateUpdate
}

// InMessage is a customer writing to a number.
type InMessage struct {
	// SenderID is the business number the customer wrote to, as the
	// provider names it: Meta's phone number id, Twilio's number digits.
	SenderID string
	// ID is the API's id for the message: its wamid or message SID.
	ID       string
	From     string // the customer's number, digits only
	Name     string
	Type     string // text, image, document, audio, video, or the API's own word
	Text     string
	MediaURL string
	At       time.Time
}

// StatusUpdate is what became of a message the business sent.
type StatusUpdate struct {
	SenderID string
	// ID is the API's id for the message, as SendTemplate or Reply gave it.
	ID        string
	Recipient string // digits only
	// Status is pending, sent, delivered, read or failed.
	Status string
	Error  string
	// Raw is the status as the provider sent it, as JSON.
	Raw string
}

// TemplateUpdate is a template's review status changing.
type TemplateUpdate struct {
	ID       string
	Name     string
	Language string
	Status   string // upper case
	Reason   string
}
