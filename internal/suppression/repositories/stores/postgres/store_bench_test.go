package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/gsoultan/panmail/internal/storetest"
)

// BenchmarkGetByEmails is the suppression check every send makes twice: once
// at admission and once again at delivery. It runs against the real engine
// (SQLite by default, PostgreSQL with PANMAIL_TEST_POSTGRES), because what it
// measures is the statement the database is handed, not Go code.
func BenchmarkGetByEmails(b *testing.B) {
	repo := NewStore(storetest.NewConnection(b))
	ctx := context.Background()
	for i := range 200 {
		sup := suppression(fmt.Sprintf("s%d", i), storetest.TenantA, fmt.Sprintf("s%d@example.com", i))
		if err := repo.Create(ctx, sup); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}

	for _, n := range []int{1, 10} {
		emails := make([]string, n)
		for i := range emails {
			emails[i] = fmt.Sprintf("r%d@example.com", i)
		}
		emails[n-1] = "s77@example.com" // one hit, the rest misses
		b.Run(fmt.Sprintf("recipients=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				found, err := repo.GetByEmails(ctx, storetest.TenantA, emails)
				if err != nil {
					b.Fatal(err)
				}
				if len(found) != 1 {
					b.Fatalf("found %d suppressions, want 1", len(found))
				}
			}
		})
	}
}
