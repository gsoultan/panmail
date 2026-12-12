package usecases

import (
	"runtime"
	"testing"
)

func TestParseCPULine(t *testing.T) {
	busy, total, ok := parseCPULine([]byte("cpu  100 5 50 800 20 3 2 10 7 0\ncpu0 1 2 3\n"))
	if !ok {
		t.Fatal("not parsed")
	}
	// total: user..steal = 100+5+50+800+20+3+2+10; idle = 800+20.
	if total != 990 || busy != 170 {
		t.Errorf("busy, total = %d, %d; want 170, 990", busy, total)
	}
	if _, _, ok := parseCPULine([]byte("cpu0 1 2 3 4")); ok {
		t.Error("a per-core line was taken for the aggregate")
	}
	if _, _, ok := parseCPULine([]byte("cpu  1 2")); ok {
		t.Error("a line with too few fields was accepted")
	}
}

func TestParseLoad15(t *testing.T) {
	cases := map[string]float64{
		"0.42 0.31 0.27 1/123 4567\n": 0.27,
		"12.00 8.50 3.75 2/900 1\n":   3.75,
		"1 2 3 1/1 1":                 3,
	}
	for in, want := range cases {
		got, ok := parseLoad15([]byte(in))
		if !ok || got != want {
			t.Errorf("parseLoad15(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	if _, ok := parseLoad15([]byte("0.1 0.2")); ok {
		t.Error("a truncated loadavg was accepted")
	}
}

func TestHostSamplerReadsWithoutAllocating(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("procfs is Linux's; elsewhere the sampler is gopsutil")
	}
	s := newHostSampler()
	t.Cleanup(s.close)
	s.cpuPercent()
	if _, ok := s.load15(); !ok {
		t.Fatal("load15 failed")
	}
	if n, ok := s.openFiles(); !ok || n == 0 {
		t.Fatalf("openFiles = %d, %v", n, ok)
	}
	if n := testing.AllocsPerRun(100, func() {
		s.cpuPercent()
		s.load15()
		s.openFiles()
	}); n != 0 {
		t.Errorf("sampling allocated %v times per call", n)
	}
}

func TestOpenFilesMatchesTheDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("procfs is Linux's")
	}
	s := newHostSampler()
	t.Cleanup(s.close)
	got, ok := s.openFiles()
	if !ok {
		t.Fatal("openFiles failed")
	}
	// The listing counts two descriptors the sampler does not: the one
	// ReadDir holds open while it reads, and the sampler's own on the
	// directory, which it subtracts.
	want := countOpenFiles()
	if diff := int(want) - int(got); diff < 1 || diff > 2 {
		t.Errorf("openFiles = %d; the directory lists %d", got, want)
	}
}

func BenchmarkHostSampler(b *testing.B) {
	s := newHostSampler()
	b.Cleanup(s.close)
	b.ReportAllocs()
	for b.Loop() {
		s.cpuPercent()
		s.load15()
		s.openFiles()
	}
}
