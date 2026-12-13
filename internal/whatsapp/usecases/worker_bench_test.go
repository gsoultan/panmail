package usecases

import (
	"context"
	"fmt"
	"testing"

	"github.com/gsoultan/qontak-sdk/qontaktest"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
)

// BenchmarkWorkerBatch claims and sends one full batch of direct WhatsApp
// deliveries to the fake Qontak, on SQLite. It reports the cost per
// delivery: the claim, the send and the write of its result.
func BenchmarkWorkerBatch(b *testing.B) {
	e := newEnv(b)
	p := e.provider()
	p.RateLimitPerMinute = maxRatePerMin
	if _, err := e.providers.Update(context.Background(), storetest.TenantA, p); err != nil {
		b.Fatal(err)
	}
	e.worker.ForgetProvider(p.ID)
	numbers := make([]string, batchSize)
	for i := range numbers {
		numbers[i] = fmt.Sprintf("62811%06d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		e.worker.limiter.Forget(p.ID) // a full rate-limit bucket each batch
		if _, err := e.sends.Send(context.Background(), storetest.TenantA, SendInput{
			ProviderID: p.ID, TemplateID: qontaktest.TemplateID, Recipients: recipients(numbers...),
			IdempotencyKey: fmt.Sprint("bench-", i),
		}); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if n := e.worker.RunOnce(context.Background()); n != batchSize {
			b.Fatalf("claimed %d", n)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*batchSize), "ns/delivery")
	_ = entities.OutcomeAccepted
}
