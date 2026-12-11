package deadtokens

import (
	"encoding/binary"
	"testing"

	"github.com/gsoultan/panmail/internal/push/entities"
)

func hash(i int) [16]byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(i))
	return entities.HashTarget(string(b[:]))
}

func TestNoFalseNegativesAndFewFalsePositives(t *testing.T) {
	f := New(100_000)
	for i := range 100_000 {
		f.Add(hash(i))
	}
	for i := range 100_000 {
		if !f.MayContain(hash(i)) {
			t.Fatalf("lost token %d", i)
		}
	}
	fp := 0
	for i := 100_000; i < 200_000; i++ {
		if f.MayContain(hash(i)) {
			fp++
		}
	}
	if rate := float64(fp) / 100_000; rate > 0.02 {
		t.Errorf("false positive rate %.4f, want about 0.01", rate)
	}
}

func TestRebuildAndFull(t *testing.T) {
	f := New(0)
	full := false
	for i := range 70_000 {
		full = f.Add(hash(i)) || full
	}
	if !full {
		t.Error("Add never reported the filter full")
	}
	hs := [][16]byte{hash(1), hash(2)}
	f.Rebuild(hs)
	if !f.MayContain(hash(1)) || !f.MayContain(hash(2)) {
		t.Error("rebuild lost a hash")
	}
	if f.Bytes() <= 0 {
		t.Error("no size reported")
	}
}

func TestLookupDoesNotAllocate(t *testing.T) {
	f := New(1000)
	h := hash(7)
	f.Add(h)
	if n := testing.AllocsPerRun(1000, func() { _ = f.MayContain(h); _ = f.MayContain(hash(8)) }); n != 0 {
		t.Errorf("MayContain allocates %v times", n)
	}
	if n := testing.AllocsPerRun(1000, func() { f.Add(h) }); n != 0 {
		t.Errorf("Add allocates %v times", n)
	}
}

func BenchmarkMayContain(b *testing.B) {
	f := New(1 << 20)
	h := hash(1)
	b.ReportAllocs()
	for b.Loop() {
		_ = f.MayContain(h)
	}
}
