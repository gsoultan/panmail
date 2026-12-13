package usecases

import (
	"context"
	"fmt"
	"testing"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/storetest"
)

// BenchmarkWorkerBatch claims and sends one full batch of pushes to the fake
// FCM, on SQLite. It reports the cost per delivery: the claim, the send and
// the write of its result.
func BenchmarkWorkerBatch(b *testing.B) {
	h := newHarness(b)
	p := h.provider()
	p.RateLimitPerSecond = 100000
	if _, err := h.providers.Update(context.Background(), storetest.TenantA, p); err != nil {
		b.Fatal(err)
	}
	h.worker.ForgetProvider(p.ID)
	in := &SendInput{ProviderID: p.ID, RecipientID: "u", Content: fcm.Content{Title: "Hi", Body: "There"}}
	for i := range batchSize {
		in.Devices = append(in.Devices, Device{Token: fmt.Sprintf("bench%04d:APA91b-%060d", i, i), Platform: entities.PlatformAndroid})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		in.IdempotencyKey = fmt.Sprint("bench-", i)
		if _, err := h.pushes.Send(context.Background(), storetest.TenantA, in); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if n := h.worker.RunOnce(context.Background()); n != batchSize {
			b.Fatalf("claimed %d", n)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*batchSize), "ns/delivery")
}
