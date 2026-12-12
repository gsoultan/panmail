package stats

import (
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
)

func TestAddDrainRestore(t *testing.T) {
	c := New()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				c.Add("t1", "p1", entities.OutcomeAccepted, entities.CodeNone, entities.PlatformAndroid)
			}
		})
	}
	wg.Wait()
	c.Add("t1", "p1", entities.OutcomeInvalidToken, entities.CodeUnregistered, entities.PlatformIOS)
	c.Add("t1", "p1", entities.Outcome(99), entities.CodeNone, entities.PlatformIOS) // ignored

	rows := c.Drain("2026-12-11")
	got := map[entities.Outcome]int64{}
	for _, r := range rows {
		if r.Day != "2026-12-11" || r.TenantID != "t1" || r.ProviderID != "p1" {
			t.Errorf("row %+v", r)
		}
		got[r.Outcome] += r.Count
	}
	if got[entities.OutcomeAccepted] != 8000 || got[entities.OutcomeInvalidToken] != 1 || len(rows) != 2 {
		t.Errorf("drained %+v", rows)
	}
	if len(c.Drain("2026-12-11")) != 0 {
		t.Error("second drain not empty")
	}
	c.Restore(rows)
	if again := c.Drain("2026-12-11"); len(again) != 2 {
		t.Errorf("restore lost rows: %+v", again)
	}
	c.Forget("p1")
	if Day(time.Date(2026, 12, 11, 23, 59, 0, 0, time.FixedZone("x", -3600))) != "2026-12-12" {
		t.Error("Day is not UTC")
	}
}

func TestAddDoesNotAllocate(t *testing.T) {
	c := New()
	c.Add("t", "p", entities.OutcomeAccepted, entities.CodeNone, entities.PlatformWeb)
	if n := testing.AllocsPerRun(1000, func() {
		c.Add("t", "p", entities.OutcomeAccepted, entities.CodeNone, entities.PlatformWeb)
	}); n != 0 {
		t.Errorf("Add allocates %v times", n)
	}
}

func TestTakeAttemptsCountsEveryOutcomeOnce(t *testing.T) {
	c := New()
	c.Add("t1", "p1", entities.OutcomeAccepted, 0, 0)
	c.Add("t1", "p2", entities.OutcomeFailed, 0, 0)
	if got := c.TakeAttempts(); got != 2 {
		t.Fatalf("TakeAttempts() = %d, want 2", got)
	}
	if got := c.TakeAttempts(); got != 0 {
		t.Fatalf("second TakeAttempts() = %d, want 0", got)
	}
}
