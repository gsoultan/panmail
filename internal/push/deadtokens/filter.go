// Package deadtokens answers "might FCM have called this token dead?" in
// memory, so the common answer, no, costs neither a database read nor an
// allocation.
//
// It is a Bloom filter over the 16-byte token hashes the database keeps. A
// "maybe" is confirmed against the database, which is the authority; a "no"
// is final. Filled at boot from the stored rows and on every new dead token,
// and rebuilt when it fills up or after expired rows are pruned, so its
// false-positive rate stays near one in a hundred.
package deadtokens

import (
	"encoding/binary"
	"math"
	"sync/atomic"
)

// falsePositiveRate is the target rate of "maybe" for a live token.
const falsePositiveRate = 0.01

// minCapacity is the smallest filter built: 64 Ki tokens, about 77 KB.
const minCapacity = 1 << 16

type bitset struct {
	words    []atomic.Uint64
	m        uint64 // bits
	k        uint64 // probes
	capacity int64
	added    atomic.Int64
}

func newBitset(capacity int64) *bitset {
	if capacity < minCapacity {
		capacity = minCapacity
	}
	ln2 := math.Ln2
	m := uint64(math.Ceil(-float64(capacity) * math.Log(falsePositiveRate) / (ln2 * ln2)))
	m = (m + 63) &^ 63
	k := uint64(math.Round(float64(m) / float64(capacity) * ln2))
	if k < 1 {
		k = 1
	}
	return &bitset{words: make([]atomic.Uint64, m/64), m: m, k: k, capacity: capacity}
}

// probes splits a hash into the two values double hashing needs.
func probes(h [16]byte) (uint64, uint64) {
	a := binary.LittleEndian.Uint64(h[:8])
	b := binary.LittleEndian.Uint64(h[8:]) | 1
	return a, b
}

func (s *bitset) add(h [16]byte) {
	a, b := probes(h)
	for i := range s.k {
		bit := (a + i*b) % s.m
		s.words[bit/64].Or(1 << (bit % 64))
	}
	s.added.Add(1)
}

func (s *bitset) mayContain(h [16]byte) bool {
	a, b := probes(h)
	for i := range s.k {
		bit := (a + i*b) % s.m
		if s.words[bit/64].Load()&(1<<(bit%64)) == 0 {
			return false
		}
	}
	return true
}

// Filter is safe for concurrent use. Adds and lookups never block each
// other; a rebuild swaps in a new filter in one step.
type Filter struct {
	cur atomic.Pointer[bitset]
}

// New builds an empty filter sized for capacity tokens.
func New(capacity int64) *Filter {
	f := &Filter{}
	f.cur.Store(newBitset(capacity))
	return f
}

// MayContain reports whether h might be a dead token. False is certain.
func (f *Filter) MayContain(h [16]byte) bool {
	return f.cur.Load().mayContain(h)
}

// Add records a dead token. It reports whether the filter is now past the
// size it was built for and should be rebuilt.
func (f *Filter) Add(h [16]byte) (full bool) {
	s := f.cur.Load()
	s.add(h)
	return s.added.Load() > s.capacity
}

// Rebuild replaces the filter with one holding exactly hashes, sized with
// room to grow. Lookups during the rebuild see the old filter, so nothing
// reads as live that was dead before.
func (f *Filter) Rebuild(hashes [][16]byte) {
	s := newBitset(int64(len(hashes)) * 2)
	for _, h := range hashes {
		s.add(h)
	}
	f.cur.Store(s)
}

// Bytes is the filter's memory, for a gauge.
func (f *Filter) Bytes() int64 {
	return int64(len(f.cur.Load().words) * 8)
}
