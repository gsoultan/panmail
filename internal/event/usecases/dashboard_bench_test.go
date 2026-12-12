package usecases_test

import (
	"testing"
	"time"

	eventpebble "github.com/gsoultan/panmail/internal/event/repositories/stores/pebble"
	"github.com/gsoultan/panmail/internal/event/usecases"
)

// BenchmarkGetPerformanceMetrics is one dashboard refresh of the System
// Health tab with a full day of resource history stored: 288 samples.
func BenchmarkGetPerformanceMetrics(b *testing.B) {
	repo, err := eventpebble.NewStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = repo.Close() })
	for range 288 {
		if err := repo.WriteResourceMetric(b.Context(), 0.4, 70<<20, 0.07); err != nil {
			b.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		h, _ := repo.GetResourceHistory(b.Context(), time.Now().Add(-24*time.Hour))
		if len(h) == 288 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	uc := usecases.NewProcessEventUsecase(repo, nil, nil, nil, nil)
	b.Cleanup(func() { _ = uc.(interface{ Close() error }).Close() })

	// The tracker loads the stored day once, when it starts.
	for {
		m, _ := uc.GetPerformanceMetrics(b.Context())
		if len(m.ResourceHistory) == 288 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	b.ReportAllocs()
	for b.Loop() {
		m, err := uc.GetPerformanceMetrics(b.Context())
		if err != nil || len(m.ResourceHistory) == 0 {
			b.Fatalf("history %d, err %v", len(m.ResourceHistory), err)
		}
	}
}
