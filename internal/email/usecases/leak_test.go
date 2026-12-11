package usecases

import (
	"testing"

	"go.uber.org/goleak"
)

// Every test in this package must leave no goroutine behind. A worker that
// outlives its owner is how a long-running gateway's goroutine count climbs
// until it is restarted.
//
// One exception: raymond's lexer goroutine, which raymond itself strands when
// a template fails to parse (see Render). The renderer bounds it; it cannot
// end it.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		goleak.IgnoreTopFunction("github.com/aymerick/raymond/lexer.(*Lexer).produce"))
}
