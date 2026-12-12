package usecases

import (
	"strings"
	"sync"
	"sync/atomic"
)

// The dashboard's two windows: the last ten minutes at the tracker's own
// cadence, and the last day at the resource interval. Both are fixed-size
// rings filled in place, so holding them costs the same on the first day as
// on the hundredth, and neither holds a pointer for the collector to scan.
const (
	liveCapacity    = 120 // ten minutes at five seconds
	historyCapacity = 288 // a day at five minutes
)

// LiveSample is one reading of the host. Times are Unix milliseconds rather
// than time.Time, which carries a pointer to its location: a ring of these is
// plain memory the garbage collector never has to look into.
type LiveSample struct {
	UnixMilli     int64
	CPUUsage      float64 // percent of every core together
	SystemLoad15  float64 // fifteen-minute load average, not divided by cores
	MemoryUsage   uint64  // bytes of live Go heap objects
	SentPerSecond float64 // emails handed to a provider
	PushPerSecond float64 // push sends FCM answered or timed out on
}

// LiveStatus is the latest of everything the System Health tab shows.
type LiveStatus struct {
	// Seq moves on every sample, so a reader can tell whether anything is
	// new without comparing figures.
	Seq     uint64
	Current LiveSample

	Goroutines    uint32
	OpenFiles     uint32
	CPUCores      uint32
	DiskUsage     uint64
	TotalMemory   uint64
	UptimeSeconds uint64

	LiveIntervalMilli    int64
	HistoryIntervalMilli int64
}

// LiveSource is what the dashboard stream reads. The event usecase satisfies
// it; it is asserted rather than added to ProcessEventUsecase, so the test
// doubles that stand in for that interface do not have to grow these.
type LiveSource interface {
	// LiveStatus copies the latest figures into dst.
	LiveStatus(dst *LiveStatus)
	// AppendLive appends, oldest first, the live samples taken after
	// afterMilli, and AppendHistory the same of the day's history. Both
	// write into dst's spare capacity, so a reader that keeps its slice
	// allocates nothing.
	AppendLive(dst []LiveSample, afterMilli int64) []LiveSample
	AppendHistory(dst []LiveSample, afterMilli int64) []LiveSample
	// ActivityVersion moves whenever an event or an inbound message is
	// recorded for the tenant; "" is every tenant's together.
	ActivityVersion(tenantID string) uint64
	// WatchPerformance is called with +1 when a reader starts wanting the
	// costlier figures (open files, disk usage) and -1 when it stops. With
	// no one watching they are not gathered.
	WatchPerformance(delta int32)
}

// ActivityNoter is told of activity recorded somewhere other than the event
// usecase, such as an inbound message, so the dashboard learns of it too.
type ActivityNoter interface {
	NoteActivity(tenantID string)
}

// sampleRing holds the most recent len(buf) samples, overwriting the oldest.
type sampleRing struct {
	buf  []LiveSample
	next int
	n    int
}

func newSampleRing(capacity int) sampleRing {
	return sampleRing{buf: make([]LiveSample, capacity)}
}

func (r *sampleRing) push(s LiveSample) {
	r.buf[r.next] = s
	r.next = (r.next + 1) % len(r.buf)
	if r.n < len(r.buf) {
		r.n++
	}
}

// appendAfter appends the samples newer than afterMilli, oldest first.
func (r *sampleRing) appendAfter(dst []LiveSample, afterMilli int64) []LiveSample {
	start := r.next - r.n
	if start < 0 {
		start += len(r.buf)
	}
	for i := range r.n {
		s := r.buf[(start+i)%len(r.buf)]
		if s.UnixMilli > afterMilli {
			dst = append(dst, s)
		}
	}
	return dst
}

// liveState is the tracker's output: written by the tracker alone, read by
// any number of dashboard streams. One RWMutex guards all of it, held only to
// copy fixed-size values, never across I/O.
type liveState struct {
	mu      sync.RWMutex
	status  LiveStatus
	live    sampleRing
	history sampleRing

	// watchers counts streams that want the costlier figures.
	watchers atomic.Int32
}

func newLiveState() *liveState {
	return &liveState{
		live:    newSampleRing(liveCapacity),
		history: newSampleRing(historyCapacity),
	}
}

// activityFeed counts recorded activity per tenant. A count rather than a
// notification: a stream compares the number it last sent with the current
// one, so a burst of a thousand events costs the reader one refresh and the
// writer a thousand atomic adds, and a slow reader can never hold a writer up.
type activityFeed struct {
	all atomic.Uint64

	mu       sync.RWMutex
	byTenant map[string]*atomic.Uint64
}

func (a *activityFeed) note(tenantID string) {
	a.all.Add(1)
	if tenantID == "" {
		return
	}
	a.mu.RLock()
	c := a.byTenant[tenantID]
	a.mu.RUnlock()
	if c == nil {
		a.mu.Lock()
		if c = a.byTenant[tenantID]; c == nil {
			if a.byTenant == nil {
				a.byTenant = make(map[string]*atomic.Uint64)
			}
			c = new(atomic.Uint64)
			// Cloned, so the key does not keep alive whatever larger
			// buffer the caller's string was cut from.
			a.byTenant[strings.Clone(tenantID)] = c
		}
		a.mu.Unlock()
	}
	c.Add(1)
}

func (a *activityFeed) version(tenantID string) uint64 {
	if tenantID == "" {
		return a.all.Load()
	}
	a.mu.RLock()
	c := a.byTenant[tenantID]
	a.mu.RUnlock()
	if c == nil {
		return 0
	}
	return c.Load()
}
