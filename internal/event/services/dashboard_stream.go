package services

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/auth/middlewares"
	"github.com/gsoultan/panmail/internal/event/usecases"
)

// Stream timing. Variables so a test can run a stream quickly.
var (
	// dashboardPoll is how often a stream looks for something new. Looking
	// is two atomic loads and a copy under a read lock, so a second costs
	// nothing measurable and keeps the counts feeling immediate.
	dashboardPoll = time.Second

	// dashboardHeartbeat bounds the silence on an idle stream, so a proxy
	// that closes quiet connections does not, and a client can tell a
	// stream that is alive from one that has quietly died.
	dashboardHeartbeat = 25 * time.Second

	// dashboardLifetime ends every stream after this long. The HTTP server's
	// WriteTimeout (120s) would otherwise cut it mid-message; ending it here,
	// cleanly, lets the client reconnect at once with what it holds, and
	// makes every reconnect a fresh check of the caller's token and role.
	dashboardLifetime = 90 * time.Second
)

// StreamDashboard implements panmailv1connect.EventServiceHandler.
//
// One goroutine per open dashboard and no queue: the stream reads the
// tracker's latest figures and the tenant's activity version once a second
// and sends only when either moved. A slow client slows only its own sends,
// and there is no buffer for it to fill.
func (s *eventService) StreamDashboard(ctx context.Context, req *connect.Request[panmailv1.StreamDashboardRequest], stream *connect.ServerStream[panmailv1.DashboardUpdate]) error {
	live, ok := s.processEventUsecase.(usecases.LiveSource)
	if !ok {
		return connect.NewError(connect.CodeUnimplemented, errors.New("live dashboard is not available"))
	}

	// The policy table admits any reader of events; the host's figures are
	// a super administrator's only, for the reason GetPerformanceMetrics is.
	wantPerf := req.Msg.IncludePerformance
	if wantPerf && middlewares.GetRole(ctx) != middlewares.RoleSuperAdmin {
		return connect.NewError(connect.CodePermissionDenied, errors.New("performance metrics are for super administrators only"))
	}
	tenantID := middlewares.GetTenantID(ctx)

	if wantPerf {
		live.WatchPerformance(1)
		defer live.WatchPerformance(-1)
	}

	ctx, cancel := context.WithTimeout(ctx, dashboardLifetime)
	defer cancel()

	w := newDashboardWriter(live, req.Msg.LiveAfterUnixMs, req.Msg.HistoryAfterUnixMs)
	ticker := time.NewTicker(dashboardPoll)
	defer ticker.Stop()

	var lastVersion, lastSeq uint64
	var lastSent time.Time
	first := true
	for {
		version := live.ActivityVersion(tenantID)
		msg := w.reset(version)
		changed := first || version != lastVersion

		if wantPerf {
			if seq := w.fillPerformance(); seq != lastSeq || first {
				lastSeq = seq
				changed = true
			} else {
				msg.Performance = nil
			}
		}

		if changed || time.Since(lastSent) >= dashboardHeartbeat {
			if err := stream.Send(msg); err != nil {
				return err
			}
			lastVersion, lastSent, first = version, time.Now(), false
		}

		select {
		case <-ctx.Done():
			// Our own deadline ends the stream as a success, so the client
			// reconnects rather than reporting an error.
			return nil
		case <-ticker.C:
		}
	}
}

// dashboardWriter builds a stream's messages in storage it owns and reuses,
// so a stream allocates its buffers once, when it opens, and after that only
// what encoding a message on the wire costs.
type dashboardWriter struct {
	live usecases.LiveSource

	msg    panmailv1.DashboardUpdate
	perf   panmailv1.PerformanceUpdate
	cur    panmailv1.PerformanceSample
	status usecases.LiveStatus

	samples  []usecases.LiveSample
	pool     []panmailv1.PerformanceSample
	livePB   []*panmailv1.PerformanceSample
	histPB   []*panmailv1.PerformanceSample
	liveFrom int64
	histFrom int64
}

func newDashboardWriter(live usecases.LiveSource, liveAfter, historyAfter int64) *dashboardWriter {
	// Enough for a full live window and a full day: the first message, and
	// every one after it, fits without growing.
	const capacity = 120 + 288
	return &dashboardWriter{
		live:     live,
		samples:  make([]usecases.LiveSample, 0, capacity),
		pool:     make([]panmailv1.PerformanceSample, capacity),
		livePB:   make([]*panmailv1.PerformanceSample, 0, capacity),
		histPB:   make([]*panmailv1.PerformanceSample, 0, capacity),
		liveFrom: liveAfter,
		histFrom: historyAfter,
	}
}

func (w *dashboardWriter) reset(version uint64) *panmailv1.DashboardUpdate {
	w.msg.ActivityVersion = version
	w.msg.Performance = nil
	return &w.msg
}

// fillPerformance sets the message's performance figures and the samples
// taken since the last message, and returns the tracker's sequence number.
func (w *dashboardWriter) fillPerformance() uint64 {
	w.live.LiveStatus(&w.status)
	st := &w.status

	setSample(&w.cur, st.Current)
	w.perf.Current = &w.cur
	w.perf.Goroutines = st.Goroutines
	w.perf.OpenFiles = st.OpenFiles
	w.perf.CpuCores = st.CPUCores
	w.perf.DiskUsage = st.DiskUsage
	w.perf.TotalMemory = st.TotalMemory
	w.perf.UptimeSeconds = st.UptimeSeconds
	w.perf.LiveIntervalMs = st.LiveIntervalMilli
	w.perf.HistoryIntervalMs = st.HistoryIntervalMilli

	used := 0
	w.samples = w.live.AppendLive(w.samples[:0], w.liveFrom)
	w.livePB, used = w.convert(w.livePB[:0], w.samples, used)
	if n := len(w.samples); n > 0 {
		w.liveFrom = w.samples[n-1].UnixMilli
	}
	w.samples = w.live.AppendHistory(w.samples[:0], w.histFrom)
	w.histPB, _ = w.convert(w.histPB[:0], w.samples, used)
	if n := len(w.samples); n > 0 {
		w.histFrom = w.samples[n-1].UnixMilli
	}
	w.perf.Live = w.livePB
	w.perf.History = w.histPB

	w.msg.Performance = &w.perf
	return st.Seq
}

// convert appends a pointer to a pooled message for each sample. The pool
// holds every sample one message can carry, so this never allocates.
func (w *dashboardWriter) convert(dst []*panmailv1.PerformanceSample, src []usecases.LiveSample, used int) ([]*panmailv1.PerformanceSample, int) {
	for _, s := range src {
		if used == len(w.pool) {
			break
		}
		pb := &w.pool[used]
		used++
		setSample(pb, s)
		dst = append(dst, pb)
	}
	return dst, used
}

func setSample(dst *panmailv1.PerformanceSample, s usecases.LiveSample) {
	dst.UnixMs = s.UnixMilli
	dst.CpuUsage = s.CPUUsage
	dst.SystemLoad_15 = s.SystemLoad15
	dst.MemoryUsage = s.MemoryUsage
	dst.SentPerSecond = s.SentPerSecond
	dst.PushPerSecond = s.PushPerSecond
}
