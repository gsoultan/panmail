package mime

import (
	"strings"
	"testing"
)

// Every byte a submission client sends reaches Parse. It must refuse what it
// cannot read, never panic, and never hand on more than its limits allow.
func FuzzParse(f *testing.F) {
	f.Add(budgetMessage)
	f.Add(crlf("From: a@example.com\nTo: b@example.net\nSubject: x\n\nhi\n"))
	f.Add(crlf("From: =?utf-8?b?w6k=?= <a@example.com>\nTo: \"x, y\" <b@example.net>\nContent-Type: text/html; charset=iso-8859-1\nContent-Transfer-Encoding: quoted-printable\n\n=E9=\n"))
	f.Add(crlf("From: a@example.com\nContent-Type: multipart/mixed; boundary=\"b\"\n\n--b\nContent-Type: multipart/mixed; boundary=\"b\"\n\n--b--\n"))
	f.Add("")

	const maxAttachments = 3
	p := NewParser(1<<10, maxAttachments)
	f.Fuzz(func(t *testing.T, raw string) {
		msg, err := p.Parse(strings.NewReader(raw), "envelope@example.com")
		if err != nil {
			return
		}
		if msg == nil || msg.Request == nil {
			t.Fatal("Parse accepted a message and returned nothing")
		}
		if n := len(msg.Request.Attachments); n > maxAttachments {
			t.Fatalf("%d attachments accepted, limit %d", n, maxAttachments)
		}
		for _, a := range msg.Request.Attachments {
			if len(a.Content) > 1<<10 {
				t.Fatalf("attachment of %d bytes accepted, limit %d", len(a.Content), 1<<10)
			}
			if strings.ContainsAny(a.Filename, "/\\\x00") {
				t.Fatalf("attachment name %q carries a path", a.Filename)
			}
		}
	})
}
