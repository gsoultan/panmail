// Package allocbudget holds panmail's allocation budget tests to one rule:
// a budget is the measured count for a hot path, with no slack, so a change
// that adds an allocation there fails CI rather than turning up months later
// in a profile.
package allocbudget

import "testing"

// runs is enough for the average to be the steady-state count; AllocsPerRun
// warms up with one call it does not count.
const runs = 200

// Check fails t when fn allocates more than budget times per call on average.
//
// Under the race detector it only logs: instrumentation adds allocations of
// its own, so a count taken there says nothing about the path. CI runs the
// suite both with and without -race, and the run without is the one that
// enforces.
func Check(t testing.TB, what string, budget int, fn func()) {
	t.Helper()
	got := testing.AllocsPerRun(runs, fn)
	if raceEnabled {
		t.Logf("%s: %.0f allocs under -race (budget %d, enforced without -race)", what, got, budget)
		return
	}
	if got > float64(budget) {
		t.Fatalf("%s allocated %.0f times per call, budget %d", what, got, budget)
	}
	if got < float64(budget) {
		t.Logf("%s allocated %.0f times, under its budget of %d: lower the budget to lock that in", what, got, budget)
	}
}
