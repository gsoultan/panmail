package logging

import (
	"testing"

	"go.uber.org/goleak"
)

// Every test in this package must leave no goroutine behind. A worker that
// outlives its owner is how a long-running gateway's goroutine count climbs
// until it is restarted.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}
