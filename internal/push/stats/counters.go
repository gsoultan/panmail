// Package stats counts push outcomes in memory and hands the counts to the
// database in batches, so recording an outcome is a few atomic adds rather
// than a write.
package stats

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
)

// block is one provider's counts. Fixed-size, so counting indexes an array and
// never allocates. 8 × 16 × 4 counters of 8 bytes is 4 KB a provider.
type block struct {
	tenantID string
	counts   [entities.NumOutcomes][entities.NumErrorCodes][entities.NumPlatforms]atomic.Int64
}

// Counters is safe for concurrent use.
type Counters struct {
	mu     sync.RWMutex
	blocks map[string]*block

	// attempts counts every outcome added since the last TakeAttempts, for
	// the dashboard's live rate. One add beside the per-provider one.
	attempts atomic.Uint64
}

// New builds an empty set of counters.
func New() *Counters {
	return &Counters{blocks: map[string]*block{}}
}

func inRange(o entities.Outcome, c entities.ErrorCode, p entities.Platform) bool {
	return o >= 0 && int(o) < entities.NumOutcomes &&
		c >= 0 && int(c) < entities.NumErrorCodes &&
		p >= 0 && int(p) < entities.NumPlatforms
}

// Add counts one outcome. It allocates only the first time a provider is
// seen.
func (c *Counters) Add(tenantID, providerID string, o entities.Outcome, code entities.ErrorCode, p entities.Platform) {
	if !inRange(o, code, p) {
		return
	}
	c.mu.RLock()
	b := c.blocks[providerID]
	c.mu.RUnlock()
	if b == nil {
		c.mu.Lock()
		b = c.blocks[providerID]
		if b == nil {
			b = &block{tenantID: tenantID}
			c.blocks[providerID] = b
		}
		c.mu.Unlock()
	}
	b.counts[o][code][p].Add(1)
	c.attempts.Add(1)
}

// TakeAttempts returns how many outcomes were added since the previous call,
// and starts counting again from zero. The dashboard's tracker calls it once a
// sample to turn the count into a rate.
func (c *Counters) TakeAttempts() uint64 {
	return c.attempts.Swap(0)
}

// Drain takes every count, leaving zero behind, and returns the non-zero
// ones stamped with day. A count added while Drain runs lands either in this
// drain or the next, never in neither.
func (c *Counters) Drain(day string) []Row {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []Row
	for providerID, b := range c.blocks {
		for o := range b.counts {
			for code := range b.counts[o] {
				for p := range b.counts[o][code] {
					n := b.counts[o][code][p].Swap(0)
					if n == 0 {
						continue
					}
					out = append(out, Row{
						TenantID:   b.tenantID,
						ProviderID: providerID,
						Day:        day,
						Outcome:    entities.Outcome(o),
						ErrorCode:  entities.ErrorCode(code),
						Platform:   entities.Platform(p),
						Count:      n,
					})
				}
			}
		}
	}
	return out
}

// Restore adds rows back after a flush failed, so the counts are written by
// the next one rather than lost.
func (c *Counters) Restore(rows []Row) {
	for _, r := range rows {
		if !inRange(r.Outcome, r.ErrorCode, r.Platform) {
			continue
		}
		c.Add(r.TenantID, r.ProviderID, r.Outcome, r.ErrorCode, r.Platform)
		c.mu.RLock()
		b := c.blocks[r.ProviderID]
		c.mu.RUnlock()
		b.counts[r.Outcome][r.ErrorCode][r.Platform].Add(r.Count - 1)
	}
}

// Forget drops a deleted provider's block, so the map does not grow with
// providers that no longer exist.
func (c *Counters) Forget(providerID string) {
	c.mu.Lock()
	delete(c.blocks, providerID)
	c.mu.Unlock()
}

// Row is one count, ready to be added to push_daily_stats.
type Row struct {
	TenantID   string
	ProviderID string
	Day        string
	Outcome    entities.Outcome
	ErrorCode  entities.ErrorCode
	Platform   entities.Platform
	Count      int64
}

// Day formats t as the statistics' day bucket.
func Day(t time.Time) string {
	return t.UTC().Format(time.DateOnly)
}
