package mime

import (
	"strings"
	"testing"

	"github.com/gsoultan/panmail/pkg/allocbudget"
)

// A typical submission: text and HTML alternatives and one attachment.
var budgetMessage = crlf(`From: App <app@example.com>
To: user@example.net, other@example.net
Subject: =?utf-8?q?Your_receipt?=
Message-ID: <abc123@example.com>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="m1"

--m1
Content-Type: multipart/alternative; boundary="a1"

--a1
Content-Type: text/plain; charset=utf-8

Thanks for your order.
--a1
Content-Type: text/html; charset=utf-8

<p>Thanks for your <b>order</b>.</p>
--a1--
--m1
Content-Type: application/pdf; name="receipt.pdf"
Content-Disposition: attachment; filename="receipt.pdf"
Content-Transfer-Encoding: base64

aGVsbG8gcGRm
--m1--
`)

// Parsing is net/mail and mime/multipart, which allocate as they go, so this
// budget is not small. It is the measured count, so a change that adds work
// per part or per header shows up here rather than in production memory.
func TestParsingASubmissionStaysWithinItsAllocationBudget(t *testing.T) {
	p := NewParser(1<<20, 10)
	allocbudget.Check(t, "parsing a submission", 119, func() {
		if _, err := p.Parse(strings.NewReader(budgetMessage), ""); err != nil {
			t.Fatal(err)
		}
	})
}

func BenchmarkParseSubmission(b *testing.B) {
	p := NewParser(1<<20, 10)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Parse(strings.NewReader(budgetMessage), ""); err != nil {
			b.Fatal(err)
		}
	}
}
