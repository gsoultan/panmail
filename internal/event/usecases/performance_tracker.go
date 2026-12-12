package usecases

import (
	"context"
	"os"
	"runtime"
	"runtime/metrics"
	"slices"
	"time"

	evententities "github.com/gsoultan/panmail/internal/event/repositories/entities"
)

// The runtime figures the tracker reads, by index into its sample slice.
// runtime/metrics rather than runtime.ReadMemStats: ReadMemStats stops the
// world to total every span, and this used to call it on every dashboard
// request; metrics.Read into a slice the tracker keeps neither stops the world
// nor allocates.
const (
	rtHeapObjects = iota
	rtGoroutines
	rtSampleCount
)

func newRuntimeSamples() []metrics.Sample {
	s := make([]metrics.Sample, rtSampleCount)
	s[rtHeapObjects].Name = "/memory/classes/heap/objects:bytes"
	s[rtGoroutines].Name = "/sched/goroutines:goroutines"
	return s
}

func sampleUint64(s metrics.Sample) uint64 {
	if s.Value.Kind() == metrics.KindUint64 {
		return s.Value.Uint64()
	}
	return 0
}

// diskEvery is how many samples pass between disk usage readings. A store's
// size moves slowly, and asking Pebble for its metrics is the one figure here
// that is not a field read, so it is read twice a minute, not every five
// seconds, and only while somebody is watching.
const diskEvery = 6

// startPerformanceTracker samples the host every perf and folds those samples
// into one history point every resource.
//
// It is the only writer of u.live. Every figure the dashboard shows is
// gathered here, once, however many dashboards are open, so a viewer costs a
// copy of what was gathered rather than another round of gathering.
func (u *processEventUsecase) startPerformanceTracker(ctx context.Context, perf, resource time.Duration) {
	defer close(u.trackerDone)

	host := newHostSampler()
	defer host.close()
	rt := newRuntimeSamples()

	u.seedHistory(ctx)

	u.live.mu.Lock()
	u.live.status.CPUCores = u.cpuCores.Load()
	u.live.status.TotalMemory = u.totalMemory.Load()
	u.live.status.LiveIntervalMilli = perf.Milliseconds()
	u.live.status.HistoryIntervalMilli = resource.Milliseconds()
	u.live.mu.Unlock()

	// Prime the CPU counter, so the first sample is a rate over one
	// period rather than nothing.
	host.cpuPercent()

	ticker := time.NewTicker(perf)
	defer ticker.Stop()
	resourceTicker := time.NewTicker(resource)
	defer resourceTicker.Stop()

	// The history point for a period is the mean of the samples taken in
	// it. It used to be whichever single five-second CPU reading happened
	// to be current when the five minutes were up, which is why the day's
	// chart jumped between 0.1% and 0.6% from one point to the next.
	var sumCPU, sumLoad float64
	var samples int
	var ticks uint64
	var last LiveSample

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			ticks++
			last = u.sample(now, perf, host, rt, ticks)
			sumCPU += last.CPUUsage
			sumLoad += last.SystemLoad15
			samples++

		case now := <-resourceTicker.C:
			point := last
			if samples > 0 {
				point.CPUUsage = sumCPU / float64(samples)
				point.SystemLoad15 = sumLoad / float64(samples)
			}
			if point.MemoryUsage == 0 {
				metrics.Read(rt)
				point.MemoryUsage = sampleUint64(rt[rtHeapObjects])
			}
			point.UnixMilli = now.UnixMilli()
			sumCPU, sumLoad, samples = 0, 0, 0

			u.live.mu.Lock()
			u.live.history.push(point)
			u.live.status.Seq++ // so a reader picks the new point up
			u.live.mu.Unlock()
			_ = u.repo.WriteResourceMetric(ctx, point.CPUUsage, point.MemoryUsage, point.SystemLoad15)
		}
	}
}

// sample takes one reading and publishes it.
func (u *processEventUsecase) sample(now time.Time, perf time.Duration, host *hostSampler, rt []metrics.Sample, tick uint64) LiveSample {
	s := LiveSample{
		UnixMilli:     now.UnixMilli(),
		SentPerSecond: float64(u.sentCounter.Swap(0)) / perf.Seconds(),
	}
	if take := u.pushAttempts.Load(); take != nil {
		s.PushPerSecond = float64((*take)()) / perf.Seconds()
	}

	metrics.Read(rt)
	s.MemoryUsage = sampleUint64(rt[rtHeapObjects])
	goroutines := uint32(sampleUint64(rt[rtGoroutines]))

	u.live.mu.RLock()
	prev := u.live.status
	u.live.mu.RUnlock()

	// A reading that fails keeps the last good one rather than dropping
	// the line to zero, which a chart shows as a crash that never happened.
	s.CPUUsage, s.SystemLoad15 = prev.Current.CPUUsage, prev.Current.SystemLoad15
	if v, ok := host.cpuPercent(); ok {
		s.CPUUsage = v
	}
	if v, ok := host.load15(); ok {
		s.SystemLoad15 = v
	}

	openFiles, disk := prev.OpenFiles, prev.DiskUsage
	if u.live.watchers.Load() > 0 {
		if v, ok := host.openFiles(); ok {
			openFiles = v
		}
		if disk == 0 || tick%diskEvery == 0 {
			disk = u.diskUsage()
		}
	}

	u.live.mu.Lock()
	st := &u.live.status
	st.Seq++
	st.Current = s
	st.Goroutines = goroutines
	st.OpenFiles = openFiles
	st.DiskUsage = disk
	st.UptimeSeconds = uint64(now.Sub(u.startTime) / time.Second)
	u.live.live.push(s)
	u.live.mu.Unlock()
	return s
}

// seedHistory loads the day's stored history into the ring, once, so a
// restart does not blank the chart. After this the store is only written:
// the dashboard reads the ring, where it used to scan and decode the day's
// samples from Pebble on every refresh.
func (u *processEventUsecase) seedHistory(ctx context.Context) {
	points, err := u.repo.GetResourceHistory(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || len(points) == 0 {
		return
	}
	slices.SortFunc(points, func(a, b evententities.ResourcePoint) int { return a.Timestamp.Compare(b.Timestamp) })
	if len(points) > historyCapacity {
		points = points[len(points)-historyCapacity:]
	}
	u.live.mu.Lock()
	defer u.live.mu.Unlock()
	for _, p := range points {
		u.live.history.push(LiveSample{
			UnixMilli:    p.Timestamp.UnixMilli(),
			CPUUsage:     p.CPUUsage,
			SystemLoad15: p.SystemLoad15,
			MemoryUsage:  p.MemoryUsage,
		})
	}
}

// LiveStatus implements LiveSource.
func (u *processEventUsecase) LiveStatus(dst *LiveStatus) {
	u.live.mu.RLock()
	*dst = u.live.status
	u.live.mu.RUnlock()
}

// AppendLive implements LiveSource.
func (u *processEventUsecase) AppendLive(dst []LiveSample, afterMilli int64) []LiveSample {
	u.live.mu.RLock()
	defer u.live.mu.RUnlock()
	return u.live.live.appendAfter(dst, afterMilli)
}

// AppendHistory implements LiveSource.
func (u *processEventUsecase) AppendHistory(dst []LiveSample, afterMilli int64) []LiveSample {
	u.live.mu.RLock()
	defer u.live.mu.RUnlock()
	return u.live.history.appendAfter(dst, afterMilli)
}

// ActivityVersion implements LiveSource.
func (u *processEventUsecase) ActivityVersion(tenantID string) uint64 {
	return u.activity.version(tenantID)
}

// WatchPerformance implements LiveSource.
func (u *processEventUsecase) WatchPerformance(delta int32) {
	u.live.watchers.Add(delta)
}

// NoteActivity implements ActivityNoter.
func (u *processEventUsecase) NoteActivity(tenantID string) {
	u.activity.note(tenantID)
}

// GetPerformanceMetrics answers the unary call from what the tracker has
// gathered. Disk usage and open files are read here as well, because a
// unary caller is not a watcher and the tracker skips them for nobody.
func (u *processEventUsecase) GetPerformanceMetrics(ctx context.Context) (PerformanceMetrics, error) {
	var st LiveStatus
	u.LiveStatus(&st)

	memory := st.Current.MemoryUsage
	goroutines := st.Goroutines
	if st.Seq == 0 {
		// Nothing sampled yet: read the runtime now rather than report zero.
		rt := newRuntimeSamples()
		metrics.Read(rt)
		memory = sampleUint64(rt[rtHeapObjects])
		goroutines = uint32(runtime.NumGoroutine())
	}

	history := u.AppendHistory(make([]LiveSample, 0, historyCapacity), time.Now().Add(-24*time.Hour).UnixMilli())
	points := make([]ResourcePoint, len(history))
	for i, p := range history {
		points[i] = ResourcePoint{
			Timestamp:    time.UnixMilli(p.UnixMilli),
			CPUUsage:     p.CPUUsage,
			MemoryUsage:  p.MemoryUsage,
			SystemLoad15: p.SystemLoad15,
		}
	}

	return PerformanceMetrics{
		SentPerSecond:   st.Current.SentPerSecond,
		PushPerSecond:   st.Current.PushPerSecond,
		CPUUsage:        st.Current.CPUUsage,
		MemoryUsage:     memory,
		UptimeSeconds:   uint64(time.Since(u.startTime).Seconds()),
		Goroutines:      goroutines,
		DiskUsage:       u.diskUsage(),
		OpenFiles:       countOpenFiles(),
		CPUCores:        u.cpuCores.Load(),
		TotalMemory:     u.totalMemory.Load(),
		SystemLoad15:    st.Current.SystemLoad15,
		ResourceHistory: points,
	}, nil
}

// countOpenFiles is the unary call's count of open descriptors.
func countOpenFiles() uint32 {
	if entries, err := os.ReadDir("/dev/fd"); err == nil {
		return uint32(len(entries))
	} else if entries, err := os.ReadDir("/proc/self/fd"); err == nil {
		return uint32(len(entries))
	}
	return 0
}
