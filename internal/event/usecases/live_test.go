package usecases

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	evententities "github.com/gsoultan/panmail/internal/event/repositories/entities"
)

func TestSampleRingKeepsTheNewestInOrder(t *testing.T) {
	r := newSampleRing(3)
	if got := r.appendAfter(nil, 0); len(got) != 0 {
		t.Fatalf("empty ring returned %d samples", len(got))
	}
	for i := int64(1); i <= 5; i++ {
		r.push(LiveSample{UnixMilli: i})
	}
	got := r.appendAfter(nil, 0)
	if len(got) != 3 || got[0].UnixMilli != 3 || got[1].UnixMilli != 4 || got[2].UnixMilli != 5 {
		t.Fatalf("ring = %+v; want the newest three, oldest first", got)
	}
	if got := r.appendAfter(nil, 4); len(got) != 1 || got[0].UnixMilli != 5 {
		t.Fatalf("after 4 = %+v; want only 5", got)
	}
	if got := r.appendAfter(nil, 5); len(got) != 0 {
		t.Fatalf("after the newest = %+v; want nothing", got)
	}
}

// A reader that keeps its slice reads the rings without allocating.
func TestSampleRingAppendDoesNotAllocate(t *testing.T) {
	r := newSampleRing(historyCapacity)
	for i := range int64(historyCapacity * 2) {
		r.push(LiveSample{UnixMilli: i + 1})
	}
	dst := make([]LiveSample, 0, historyCapacity)
	if n := testing.AllocsPerRun(100, func() { dst = r.appendAfter(dst[:0], 0) }); n != 0 {
		t.Errorf("appendAfter allocated %v times per call", n)
	}
}

func TestActivityFeedCountsPerTenantAndInTotal(t *testing.T) {
	var a activityFeed
	a.note("a")
	a.note("a")
	a.note("b")
	a.note("")
	if got := a.version("a"); got != 2 {
		t.Errorf("tenant a = %d; want 2", got)
	}
	if got := a.version("b"); got != 1 {
		t.Errorf("tenant b = %d; want 1", got)
	}
	if got := a.version("nobody"); got != 0 {
		t.Errorf("a tenant with no activity = %d; want 0", got)
	}
	if got := a.version(""); got != 4 {
		t.Errorf("every tenant = %d; want 4", got)
	}
}

// Recording an event is the hot path: after a tenant's first event, noting
// activity is a read-locked lookup and an atomic add.
func TestActivityFeedNoteDoesNotAllocate(t *testing.T) {
	var a activityFeed
	tenant := "tenant-1"
	a.note(tenant)
	if n := testing.AllocsPerRun(1000, func() { a.note(tenant); _ = a.version(tenant) }); n != 0 {
		t.Errorf("note allocated %v times per call", n)
	}
}

func TestActivityFeedIsSafeForConcurrentUse(t *testing.T) {
	var a activityFeed
	var wg sync.WaitGroup
	tenants := []string{"a", "b", "c", "d"}
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 1000 {
				a.note(tenants[i%len(tenants)])
			}
		}()
		go func() {
			defer wg.Done()
			for range 1000 {
				_ = a.version(tenants[i%len(tenants)])
			}
		}()
	}
	wg.Wait()
	if got := a.version(""); got != 8000 {
		t.Errorf("total = %d; want 8000", got)
	}
}

// historyRepo serves a stored day of resource history, newest first as the
// Pebble store returns it.
type historyRepo struct {
	samplingRepo
	points []evententities.ResourcePoint
}

func (h *historyRepo) GetResourceHistory(context.Context, time.Time) ([]evententities.ResourcePoint, error) {
	return h.points, nil
}

// The tracker publishes live samples and history points, starts from the
// stored history so a restart does not blank the chart, and moves Seq for
// each so a reader notices.
func TestTrackerPublishesSamplesAndSeedsHistory(t *testing.T) {
	previous := [2]time.Duration{performanceInterval, resourceInterval}
	performanceInterval, resourceInterval = 2*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { performanceInterval, resourceInterval = previous[0], previous[1] })

	now := time.Now()
	repo := &historyRepo{points: []evententities.ResourcePoint{
		{Timestamp: now.Add(-10 * time.Minute), CPUUsage: 2, MemoryUsage: 20, SystemLoad15: 0.2},
		{Timestamp: now.Add(-15 * time.Minute), CPUUsage: 1, MemoryUsage: 10, SystemLoad15: 0.1},
	}}
	uc := NewProcessEventUsecase(repo, nil, nil, nil, nil).(*processEventUsecase)
	t.Cleanup(func() { _ = uc.Close() })

	deadline := time.Now().Add(5 * time.Second)
	var hist []LiveSample
	for time.Now().Before(deadline) {
		hist = uc.AppendHistory(hist[:0], 0)
		if len(hist) >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(hist) < 3 {
		t.Fatalf("history has %d points; want the two stored and at least one new", len(hist))
	}
	if hist[0].CPUUsage != 1 || hist[1].CPUUsage != 2 {
		t.Errorf("stored history = %+v, %+v; want it oldest first", hist[0], hist[1])
	}
	for i := 1; i < len(hist); i++ {
		if hist[i].UnixMilli <= hist[i-1].UnixMilli {
			t.Fatalf("history out of order at %d: %+v", i, hist)
		}
	}
	if hist[2].MemoryUsage == 0 {
		t.Error("a new history point has no memory figure")
	}

	var st LiveStatus
	uc.LiveStatus(&st)
	if st.Seq == 0 || st.Current.UnixMilli == 0 || st.Current.MemoryUsage == 0 || st.Goroutines == 0 {
		t.Errorf("status after sampling = %+v; want a populated current sample", st)
	}
	if live := uc.AppendLive(nil, 0); len(live) == 0 {
		t.Error("no live samples")
	}
}

// Every viewer reads what the tracker gathered; the gathering itself, with
// nobody watching, allocates nothing.
func TestSampleDoesNotAllocate(t *testing.T) {
	uc := newTestUsecaseWithoutTracker()
	host := newHostSampler()
	t.Cleanup(host.close)
	rt := newRuntimeSamples()
	now := time.Now()
	var tick uint64
	n := testing.AllocsPerRun(200, func() {
		tick++
		uc.sample(now, 5*time.Second, host, rt, tick)
	})
	if n != 0 {
		t.Errorf("sample allocated %v times per call", n)
	}
}

func newTestUsecaseWithoutTracker() *processEventUsecase {
	return &processEventUsecase{repo: &samplingRepo{}, startTime: time.Now(), live: newLiveState()}
}

func BenchmarkTrackerSample(b *testing.B) {
	uc := newTestUsecaseWithoutTracker()
	host := newHostSampler()
	b.Cleanup(host.close)
	rt := newRuntimeSamples()
	now := time.Now()
	b.ReportAllocs()
	var tick uint64
	for b.Loop() {
		tick++
		uc.sample(now, 5*time.Second, host, rt, tick)
	}
}

// BenchmarkLiveRead is what one stream does on each poll: the status and the
// samples it has not yet sent.
func BenchmarkLiveRead(b *testing.B) {
	uc := newTestUsecaseWithoutTracker()
	for i := range int64(liveCapacity) {
		uc.live.live.push(LiveSample{UnixMilli: i + 1})
	}
	var st LiveStatus
	dst := make([]LiveSample, 0, liveCapacity)
	b.ReportAllocs()
	for b.Loop() {
		uc.LiveStatus(&st)
		dst = uc.AppendLive(dst[:0], liveCapacity-1)
		_ = uc.ActivityVersion("tenant")
	}
	runtime.KeepAlive(dst)
}

func TestSampleCountsPushBesideEmail(t *testing.T) {
	uc := newTestUsecaseWithoutTracker()
	host := newHostSampler()
	t.Cleanup(host.close)
	rt := newRuntimeSamples()

	uc.sentCounter.Add(10)
	pushed := uint64(25)
	uc.SetPushAttemptsSource(func() uint64 { n := pushed; pushed = 0; return n })

	s := uc.sample(time.Now(), 5*time.Second, host, rt, 1)
	if s.SentPerSecond != 2 || s.PushPerSecond != 5 {
		t.Fatalf("sample = %v email/s, %v push/s; want 2 and 5", s.SentPerSecond, s.PushPerSecond)
	}
	s = uc.sample(time.Now(), 5*time.Second, host, rt, 2)
	if s.PushPerSecond != 0 {
		t.Fatalf("push rate did not reset: %v", s.PushPerSecond)
	}
}
