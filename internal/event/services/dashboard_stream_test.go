package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/api/panmail/v1/panmailv1connect"
	"github.com/gsoultan/panmail/internal/auth/middlewares"
	"github.com/gsoultan/panmail/internal/event/usecases"
)

// fakeLive is a LiveSource a test drives by hand. It embeds the usecase
// interface so it can stand in for one; only the live methods are called.
type fakeLive struct {
	usecases.ProcessEventUsecase

	mu       sync.Mutex
	status   usecases.LiveStatus
	live     []usecases.LiveSample
	history  []usecases.LiveSample
	version  atomic.Uint64
	watchers atomic.Int32
}

func (f *fakeLive) LiveStatus(dst *usecases.LiveStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*dst = f.status
}

func after(dst, src []usecases.LiveSample, ms int64) []usecases.LiveSample {
	for _, s := range src {
		if s.UnixMilli > ms {
			dst = append(dst, s)
		}
	}
	return dst
}

func (f *fakeLive) AppendLive(dst []usecases.LiveSample, ms int64) []usecases.LiveSample {
	f.mu.Lock()
	defer f.mu.Unlock()
	return after(dst, f.live, ms)
}

func (f *fakeLive) AppendHistory(dst []usecases.LiveSample, ms int64) []usecases.LiveSample {
	f.mu.Lock()
	defer f.mu.Unlock()
	return after(dst, f.history, ms)
}

func (f *fakeLive) ActivityVersion(string) uint64 { return f.version.Load() }
func (f *fakeLive) WatchPerformance(d int32)      { f.watchers.Add(d) }

func (f *fakeLive) addLive(ms int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := usecases.LiveSample{UnixMilli: ms, CPUUsage: float64(ms)}
	f.live = append(f.live, s)
	f.status.Seq++
	f.status.Current = s
}

// fastStream shortens the stream's timing for the test.
func fastStream(t *testing.T, lifetime time.Duration) {
	t.Helper()
	prev := [3]time.Duration{dashboardPoll, dashboardHeartbeat, dashboardLifetime}
	dashboardPoll, dashboardHeartbeat, dashboardLifetime = 2*time.Millisecond, time.Hour, lifetime
	t.Cleanup(func() { dashboardPoll, dashboardHeartbeat, dashboardLifetime = prev[0], prev[1], prev[2] })
}

// serve runs the event service with the caller's role set on every request,
// as the auth middleware would.
func serve(t *testing.T, live *fakeLive, role string) panmailv1connect.EventServiceClient {
	t.Helper()
	path, handler := panmailv1connect.NewEventServiceHandler(NewEventService(live, nil))
	mux := http.NewServeMux()
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := middlewares.WithPrincipal(r.Context(), &middlewares.Principal{
			Kind: middlewares.PrincipalUser, UserID: "u1", TenantID: "t1", Role: role,
		})
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return panmailv1connect.NewEventServiceClient(srv.Client(), srv.URL)
}

func TestStreamDashboardRefusesHostFiguresToTenantRoles(t *testing.T) {
	fastStream(t, time.Minute)
	live := &fakeLive{}
	client := serve(t, live, middlewares.RoleAdmin)

	stream, err := client.StreamDashboard(t.Context(), connect.NewRequest(&panmailv1.StreamDashboardRequest{IncludePerformance: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if stream.Receive() {
		t.Fatal("an administrator received host figures")
	}
	if got := connect.CodeOf(stream.Err()); got != connect.CodePermissionDenied {
		t.Fatalf("error = %v; want permission denied", stream.Err())
	}
	if live.watchers.Load() != 0 {
		t.Error("a refused stream registered as a watcher")
	}
}

// Activity alone is open to any reader of events, without host figures.
func TestStreamDashboardSendsActivityToTenantRoles(t *testing.T) {
	fastStream(t, time.Minute)
	live := &fakeLive{}
	live.addLive(1)
	client := serve(t, live, middlewares.RoleViewer)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := client.StreamDashboard(ctx, connect.NewRequest(&panmailv1.StreamDashboardRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	if !stream.Receive() {
		t.Fatalf("no first message: %v", stream.Err())
	}
	if stream.Msg().Performance != nil {
		t.Error("host figures sent to a stream that did not ask for them")
	}

	live.version.Add(1)
	if !stream.Receive() {
		t.Fatalf("no message after activity: %v", stream.Err())
	}
	if got := stream.Msg().ActivityVersion; got != 1 {
		t.Errorf("activity version = %d; want 1", got)
	}
}

// The first message carries everything held; after that only what is new,
// and nothing at all while nothing changes.
func TestStreamDashboardSendsOnlyWhatIsNew(t *testing.T) {
	fastStream(t, time.Minute)
	live := &fakeLive{}
	live.history = []usecases.LiveSample{{UnixMilli: 10}, {UnixMilli: 20}}
	live.addLive(100)
	live.addLive(200)
	client := serve(t, live, middlewares.RoleSuperAdmin)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := client.StreamDashboard(ctx, connect.NewRequest(&panmailv1.StreamDashboardRequest{
		IncludePerformance: true,
		LiveAfterUnixMs:    100, // the client already holds the first sample
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	if !stream.Receive() {
		t.Fatalf("no first message: %v", stream.Err())
	}
	perf := stream.Msg().Performance
	if perf == nil || len(perf.Live) != 1 || perf.Live[0].UnixMs != 200 || len(perf.History) != 2 {
		t.Fatalf("first message = %v; want the one live sample not held and both history points", perf)
	}
	if perf.Current.GetUnixMs() != 200 {
		t.Errorf("current = %v; want the newest sample", perf.Current)
	}

	// Nothing changes for a while: nothing is sent. Then one sample is.
	received := make(chan *panmailv1.DashboardUpdate, 4)
	go func() {
		for stream.Receive() {
			received <- stream.Msg()
		}
		close(received)
	}()
	select {
	case m := <-received:
		t.Fatalf("a message was sent with nothing new: %v", m)
	case <-time.After(50 * time.Millisecond):
	}

	live.addLive(300)
	select {
	case m := <-received:
		if p := m.Performance; p == nil || len(p.Live) != 1 || p.Live[0].UnixMs != 300 || len(p.History) != 0 {
			t.Fatalf("update = %v; want just the new sample", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new sample was never sent")
	}
}

// A stream ends itself, cleanly, at its lifetime, and leaves nothing behind.
func TestStreamDashboardEndsCleanlyAtItsLifetime(t *testing.T) {
	fastStream(t, 30*time.Millisecond)
	live := &fakeLive{}
	live.addLive(1)
	client := serve(t, live, middlewares.RoleSuperAdmin)

	stream, err := client.StreamDashboard(t.Context(), connect.NewRequest(&panmailv1.StreamDashboardRequest{IncludePerformance: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	done := make(chan error, 1)
	go func() {
		for stream.Receive() {
		}
		done <- stream.Err()
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stream ended with %v; want a clean end", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its lifetime")
	}
	waitFor(t, func() bool { return live.watchers.Load() == 0 }, "the watcher count to return to zero")
}

// A client that goes away ends the stream on the server.
func TestStreamDashboardStopsWhenTheClientLeaves(t *testing.T) {
	fastStream(t, time.Minute)
	live := &fakeLive{}
	live.addLive(1)
	client := serve(t, live, middlewares.RoleSuperAdmin)

	ctx, cancel := context.WithCancel(t.Context())
	stream, err := client.StreamDashboard(ctx, connect.NewRequest(&panmailv1.StreamDashboardRequest{IncludePerformance: true}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatalf("no first message: %v", stream.Err())
	}
	waitFor(t, func() bool { return live.watchers.Load() == 1 }, "the stream to register")
	cancel()
	_ = stream.Close()
	waitFor(t, func() bool { return live.watchers.Load() == 0 }, "the server to end the stream")
}

func TestStreamDashboardWithoutALiveSourceIsUnimplemented(t *testing.T) {
	fastStream(t, time.Minute)
	svc := NewEventService(struct{ usecases.ProcessEventUsecase }{}, nil)
	err := svc.StreamDashboard(t.Context(), connect.NewRequest(&panmailv1.StreamDashboardRequest{}), nil)
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnimplemented {
		t.Fatalf("err = %v; want unimplemented", err)
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// BenchmarkDashboardWriter is the work of one stream message after the
// first: the status, the new sample, and the proto it goes into.
func BenchmarkDashboardWriter(b *testing.B) {
	live := &fakeLive{}
	for i := range int64(120) {
		live.addLive(i + 1)
	}
	w := newDashboardWriter(live, 119, 0)
	b.ReportAllocs()
	for b.Loop() {
		w.liveFrom = 119
		w.reset(1)
		w.fillPerformance()
	}
}
