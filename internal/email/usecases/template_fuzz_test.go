package usecases

import (
	"strings"
	"testing"
)

// Template data and stored bodies are tenant-supplied. Reading a timestamp
// from any string must not panic, and must not claim one outside its bounds.
func FuzzParseTimestamp(f *testing.F) {
	for _, s := range []string{"2026-12-01T10:00:00Z", "2026-12-01", "Mon, 02 Jan 2006 15:04:05 -0700", "", "not a date"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if _, ok := parseTimestamp(s); ok && (len(s) < 10 || len(s) > 40) {
			t.Fatalf("read a timestamp from %d bytes, outside the bounds that keep it cheap", len(s))
		}
	})
}

// Link rewriting runs over every tracked HTML body. It must not panic, must
// leave a body with no links alone, and must not invent links.
func FuzzRewriteLinks(f *testing.F) {
	f.Add(linkBody(3))
	f.Add(`<a href="#top">x</a><a href='https://example.com/a?b=1&amp;c=2'>y</a>`)
	f.Add(`<a href="javascript:alert(1)">x</a>`)
	f.Add("")
	u := linkRewriter()
	f.Fuzz(func(t *testing.T, body string) {
		out := u.rewriteLinks(body, testTenantID, "msg-1", "someone@example.com", "c29tZW9uZQ")
		if !strings.Contains(body, "href") && out != body {
			t.Fatal("a body with no links was changed")
		}
		if strings.Count(out, "/track/click/") > strings.Count(body, "href")+strings.Count(body, "/track/click/") {
			t.Fatal("more tracked links came out than links went in")
		}
	})
}
